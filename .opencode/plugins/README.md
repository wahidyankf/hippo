---
description: Indexes the repository-owned OpenCode plugins
when_to_use: Use when locating OpenCode policy and session hooks for this checkout
---

# OpenCode Plugins

[`agent-policy.ts`](agent-policy.ts) registers an `execute.before` tool hook with the OpenCode plugin host. Before each
tool call, it asks the [shared client](../../scripts/agent-policy-client.ts) for a decision from the
[repository endpoint](../../scripts/agent-policy-hook.sh). A deny, an unrecognised decision, or an unanswered endpoint
refuses the call. Protected-path data lives in [repository agent policy](../../.agents/agent-policy.json). The
[permission rules](../opencode.json) apply to OpenCode's read and edit tools.

[`generate-adapters.ts`](generate-adapters.ts) generates this machine's ignored agent adapters when OpenCode loads the
project and when it creates a session.

Serena registration is deferred in OpenCode. The global adapter routes ordinary operations to other repositories.

[Its test](../../scripts/opencode-agent-policy.test.sh) runs in the `hook-transport-tests` gate against a fake host
context. It does not prove that an installed OpenCode runs the hook in a session.
