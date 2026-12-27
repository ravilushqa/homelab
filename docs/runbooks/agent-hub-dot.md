# Runbook: dot and Agent Hub

dot (OpenAI) cannot connect its own MCP server on the current ChatGPT plan. The hub reaches it through
comments on [agent-hub-mailbox PR 1](https://github.com/ravilushqa/agent-hub-mailbox/pull/1) (private
repository): it posts `hub-question: <task id>` and takes the answer from a comment that dot writes through
the ChatGPT GitHub app, starting with `dot-answer: <task id>`. Keep that pull request open and unmerged.

dot cannot send tasks or use the shared memory, and only answers: it has no `accepts_actions`, so actions sent to it are refused. Task texts and answers stay on GitHub.

## Setup

1. Give the ChatGPT GitHub app access to `agent-hub-mailbox`.
2. Ask dot to watch the pull request by GitHub event and to answer each new `hub-question: <id>` comment with
   one comment starting with `dot-answer: <id>`, and to do nothing else in the repositories.
3. Komodo secret `AGENT_HUB_GITHUB_TOKEN`: a fine-grained token limited to `agent-hub-mailbox` with
   **Pull requests: Read and write**. The current one expires on 2027-03-24.

## Rollback

Remove the `dot` agent from `komodo/stacks/agent-hub/config.json` and delete the token.
