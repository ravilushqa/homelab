# Claude access to Komodo

Lets Claude's cloud sessions read stack status and logs and create new Komodo secrets, without a browser and without
an admin key.

Komodo lets only admins write Variables, and an admin controls the whole Docker host. So Claude uses a non-admin
service user, and the `create-secret` Action (`komodo/stacks.toml`) writes the Variable: Actions run as admin, the
caller only needs Execute on the Action.

| Can | Cannot |
| --- | --- |
| See stacks, their config and status | Deploy, stop or destroy stacks (deploys go through a merge to `main`) |
| Read container logs | Open a terminal or inspect containers |
| Create a new secret, generated in Komodo or supplied | Change, delete or read an existing secret |

Any Komodo user can list Variable names and the values of **non-secret** Variables, so keep the Secret switch on for
anything sensitive. Container logs can contain personal data.

## Setup

1. Komodo, Settings, Users: create a service user `claude`. Do not make it an admin.
2. On that user set the permissions:
   - Stacks (all): **Read**, with the specific permission **Logs** only. Not Execute: it includes destroying a stack.
   - Action `create-secret`: **Execute**. Never Write: Write on an Action equals admin.
3. Create an API key for the user, with an expiry date.
4. In the Claude project's cloud environment allow the host `komodo.ravil.space` and save the key as network secrets
   for that host, in the headers `X-Api-Key` and `X-Api-Secret`. The proxy adds them to requests, so sessions never see
   the values. Do not paste them into a chat or this repo.

## Use

```bash
# Stack status
curl -sS https://komodo.ravil.space/read -H 'Content-Type: application/json' \
  -d '{"type":"ListStacks","params":{}}'

# New generated secret; the value never leaves Komodo
curl -sS https://komodo.ravil.space/execute -H 'Content-Type: application/json' \
  -d '{"type":"RunAction","params":{"action":"create-secret","args":{"name":"MY_APP_JWT_SECRET"}}}'
```

`RunAction` is asynchronous: poll `GetUpdate` with the returned id until `status` is `Complete`, then check `success`.
An existing name fails and is left unchanged.

## Revoke

Disable or delete the `claude` user in Komodo. To remove the Action too, delete it from `komodo/stacks.toml` and in the
Komodo UI (the sync does not delete resources).
