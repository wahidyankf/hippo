# Pi Policy Extension

Adapted from the `ose-rules` standard Pi Policy Extension at `43d7a58`. Observed against Pi 1.4.0; verify again before
relying on a newer release.

[`.pi/extensions/agent-policy.js`](../../../.pi/extensions/agent-policy.js) sends every model tool call to the
repository policy endpoint, the same one any other tracked policy hook invokes. It adds no second policy: protected
paths and the resource boundary stay in the endpoint. This checkout pins no `hippo.lock`, so the endpoint requires no
boundary here.

## What It Refuses

- Every call the endpoint refuses, such as a read of a secret or environment file.
- Every call the endpoint cannot answer: missing, failing, or unreadable output refuses.
- A built-in tool call that carries an argument the tool does not declare.
- A `grep` with an including glob. `grep` runs only with no glob, an empty one, or one that starts with `!`.

## Precondition: Git Ignores Every Protected Path

The extension judges what a call names, not what a search returns. Git therefore ignores every path that
[the policy](../../../.agents/agent-policy.json) protects, in every letter case, except the allowed template. No nested
ignore file re-includes one.

## What Pi Does Not Do

- It loads project extensions only from `.pi/extensions/` under the directory it was started in, and only in a project
  the user trusts. A session started in a subdirectory, or without trust, has no guard.
- It has no built-in subagents. An extension the user installs reads `.pi/agents/`.
- It has no built-in web tool, so its profile declares `network` unsupported.

## Enforcement

[`scripts/pi-agent-policy.test.sh`](../../../scripts/pi-agent-policy.test.sh) loads the extension against a disposable
checkout holding the repository's own policy files, in the `hook-transport-tests` gate. That a given Pi session loaded
it is unenforced by decision, because only a live session shows it.
