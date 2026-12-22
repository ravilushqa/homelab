#!/usr/bin/env python3
"""Give the Paperless MCP server its own non-admin user.

Runs in the paperless-ngx image next to the webserver. It creates the user with a fixed set of
permissions, writes its API token to a file for the MCP server, and keeps sharing objects with it:
Paperless shows an object only to its owner unless it is shared, and nearly everything is owned by
the admin. Grants are only ever added; owners and other users' grants are not touched.
"""

import logging
import os
import time
from pathlib import Path

USERNAME = "claude-mcp"
TOKEN_FILE = Path(os.environ.get("TOKEN_FILE", "/run/paperless-mcp/token"))
INTERVAL_SECONDS = int(os.environ.get("INTERVAL_SECONDS", "30"))

# Model name -> actions. No delete, no users, settings, mail or workflows.
GLOBAL_PERMISSIONS = {
    "document": ("view", "add", "change"),
    "tag": ("view", "add", "change"),
    "correspondent": ("view", "add", "change"),
    "documenttype": ("view", "add", "change"),
    "storagepath": ("view", "add", "change"),
    "note": ("view", "add"),
    "customfield": ("view",),
    "savedview": ("view",),
    "paperlesstask": ("view",),
    "uisettings": ("view",),
}
# Model name -> action shared on every object
SHARED_OBJECTS = {
    "document": "change",
    "tag": "change",
    "correspondent": "change",
    "documenttype": "change",
    "storagepath": "change",
    "savedview": "view",
}

logger = logging.getLogger("paperless_mcp_access")


def ensure_user():
    from django.contrib.auth.models import Permission, User

    user, created = User.objects.get_or_create(username=USERNAME)
    if created:
        user.set_unusable_password()
    user.is_active = True
    user.is_staff = user.is_superuser = False
    user.save()
    user.groups.clear()

    codenames = {f"{action}_{model}" for model, actions in GLOBAL_PERMISSIONS.items() for action in actions}
    permissions = list(Permission.objects.filter(content_type__app_label="documents", codename__in=codenames))
    missing = codenames - {permission.codename for permission in permissions}
    if missing:
        raise RuntimeError(f"unknown Paperless permissions: {', '.join(sorted(missing))}")
    user.user_permissions.set(permissions)
    return user


def write_token(user):
    from rest_framework.authtoken.models import Token

    token, _ = Token.objects.get_or_create(user=user)
    temporary = TOKEN_FILE.with_suffix(".tmp")
    temporary.write_text(token.key)
    temporary.replace(TOKEN_FILE)


def share_objects(user):
    from django.apps import apps
    from documents.permissions import permitted_object_ids, set_permissions_for_objects
    from documents.tasks import index_document

    for name, action in SHARED_OBJECTS.items():
        model = apps.get_model("documents", name)
        hidden = model.objects.exclude(pk__in=permitted_object_ids(user, model, f"{action}_{name}"))
        if name == "document":
            hidden = hidden.filter(root_document__isnull=True)  # versions follow their root
        pks = list(hidden.values_list("pk", flat=True))
        if not pks:
            continue
        set_permissions_for_objects({action: {"users": [user.pk]}}, model, pks, merge=True)
        if name == "document":
            # Full-text search filters by grants stored in the index. Reindex without the usual
            # bulk-edit task, which would bump "modified" and trigger workflows.
            for pk in pks:
                index_document.delay(pk)
        logger.info("shared %d %s object(s) with %s", len(pks), name, USERNAME)


def main():
    import django

    os.environ.setdefault("DJANGO_SETTINGS_MODULE", "paperless.settings")
    django.setup()
    # Own handler: Paperless configures the root logger for its log files
    handler = logging.StreamHandler()
    handler.setFormatter(logging.Formatter("%(asctime)s %(levelname)s %(message)s"))
    logger.addHandler(handler)
    logger.setLevel(logging.INFO)
    logger.propagate = False

    from django.db import close_old_connections

    # Any error ends the process; Docker restarts it (for example while the webserver migrates)
    user = ensure_user()
    share_objects(user)
    write_token(user)
    logger.info("user %s is ready", USERNAME)
    while True:
        time.sleep(INTERVAL_SECONDS)
        close_old_connections()
        share_objects(user)


if __name__ == "__main__":
    main()
