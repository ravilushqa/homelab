# Paperless-GPT retry guards

The document counters `OCR_MAX_RETRIES` and `AUTO_TAG_MAX_RETRIES` are set to 1; 0 disables their limit. In paperless-gpt v0.31.0, the metadata client treats `LLM_MAX_RETRIES` values of 0 or less as the default of 3. Setting it to 1 permits at most two provider attempts per metadata operation: the initial attempt and one retry. The separate vision client accepts `VISION_LLM_MAX_RETRIES=0` to disable its provider retries.

These controls reduce retries; they do not enforce a hard $5 spending cap. Failed tag removal or restarts can lead to additional attempts. Before paid recovery, independently provision and verify an enforced budget. For the OpenAI metadata provider in v0.31.0, `LLM_MAX_TOKENS` is ignored and is therefore not set here.

Documents longer than `OCR_LIMIT_PAGES` must be explicitly held for metadata-only processing, with existing OCR preserved. Compose cannot enforce this per-document policy by itself; operators must enforce it during recovery.

# Duplicates

`PAPERLESS_CONSUMER_DELETE_DUPLICATES` is on: a file whose checksum matches a document already in Paperless, including one in the trash, is discarded instead of consumed. To import a deleted document again, empty the trash first. Documents imported before this setting stay as they are.

# Built-in Paperless AI

Paperless-ngx's own AI runs next to paperless-gpt:

- **Paperless-ngx:** on-demand suggestions, document chat and similar documents. The LLM is `openai/gpt-6-luna` through OpenRouter, with the same key as paperless-gpt. Embeddings are computed locally.
- **paperless-gpt:** vision OCR (Paperless only offers Azure AI for remote OCR) and tag-triggered metadata.

The LLM index is built by the nightly task (02:10). To build it right away, run `document_llmindex rebuild` in the `webserver` container. `PAPERLESS_WORKER_TIMEOUT` is 4 hours because a full rebuild on CPU does not fit in the default 30 minutes; the limit applies to every background task, and with one worker a long task delays the queue behind it.

To tag new documents automatically with the built-in AI, create a workflow with the "Apply AI Suggestions" action in the Paperless UI. Do not let it and `paperless-gpt-auto` process the same documents, or each one is paid for twice.

# MCP server for Claude

`paperless-mcp` ([mcp-server-paperless](https://github.com/gardenbaum/mcp-server-paperless)) lets Claude search, read, upload and file documents through a claude.ai custom connector at `https://paperless-mcp.ravil.space/mcp`.

- **Rights:** it acts as the Paperless user `claude-mcp`, whoever signs in. That user is not an admin: it can view, add and change documents, tags, correspondents, document types and storage paths, and add notes. It cannot delete anything or reach users, settings, mail or workflows. Only the `core` toolset is on. `PAPERLESS_MCP_READ_ONLY: "true"` makes it read-only.
- **User and sharing:** `paperless-mcp-access` (`scripts/paperless_mcp_access.py`) creates `claude-mcp`, resets its permissions on every start and writes its token to the `mcp-token` volume, so there is no secret to set. Paperless shows an object only to its owner unless it is shared, so every 30 seconds it also shares everything `claude-mcp` cannot change yet. It only adds grants and leaves owners as they are. Do not edit `claude-mcp` in the Paperless UI; change the script, then recreate the container.
- **Access:** sign-in goes through Pocket ID. `/mcp`, `/token`, `/register` and `/.well-known/oauth-*` accept only [Anthropic's connector ranges](https://platform.claude.com/docs/en/api/ip-addresses); update the `ipallowlist` label if they change. The ranges are shared by all Anthropic customers, so they are not a replacement for the sign-in.
- **State:** OAuth sessions are stored encrypted in the `mcp-oauth` volume. Deleting it, or changing `PAPERLESS_MCP_OIDC_JWT_SIGNING_KEY`, signs Claude out.

Setup:

1. In Pocket ID create a confidential OIDC client with the callback URL `https://paperless-mcp.ravil.space/auth/callback`, and allow only a group that contains just you.
   Then add an API (Administration, APIs) with the resource URI `https://paperless-mcp.ravil.space/mcp` and give the client access to it **on behalf of people**, without permissions. Claude names this resource when it signs in, the MCP server passes it on, and Pocket ID rejects resources it does not know (`The 'resource' or 'scope' parameter is invalid`).
2. In Komodo set `PAPERLESS_MCP_OIDC_CLIENT_ID`, `PAPERLESS_MCP_OIDC_CLIENT_SECRET` and `PAPERLESS_MCP_OIDC_JWT_SIGNING_KEY` (`openssl rand -hex 32`) **before** deploying: without them the whole stack refuses to deploy (running containers stay up).
3. In claude.ai, Settings, Connectors, add a custom connector with the URL above and leave the OAuth client fields empty.
