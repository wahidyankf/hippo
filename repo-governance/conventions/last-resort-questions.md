# Last-Resort Questions

Exhaust the repository before asking. A question whose answer is written down costs the reader more than it costs the
asker.

## Before Asking

- Read the governing document. Root [`AGENTS.md`](../../AGENTS.md) is an index into every rule this repository has.
- Read the specification. `specs/behaviours/` is canonical for what the binary does, and `specs/architecture.md` for how
  it is built.
- Run the thing. A gate, a `--help`, or a one-line probe answers most questions about behaviour faster than a message
  does, and answers them with evidence.
- Check whether the ambiguity changes anything. Where two readings lead to the same work, pick one, say which, and
  continue.

## When to Ask

Ask when proceeding under any reading would be unsafe, would destroy something, or would make the work useless if the
guess were wrong. Ask once, with the options and a recommendation, rather than serially.

Ask at the right moment: do everything the answer does not block first, so the question arrives with the rest of the
work already done.

## How to Ask

State what was tried, what the repository says, and what the two possible readings would each produce. A question that
arrives with that context is a decision the reader can make in one pass; a question without it is a request to redo the
investigation.

## Handed-Over Steps

Hand the user only a step that needs the user's own access, presence, or a new decision.

Before listing, asking for, or handing over a step, check whether the user has already decided or approved it (in the
conversation, an approved plan, or a recorded decision), and whether your own access and tools can carry it out. Do a
step the user already approved, or one you can do yourself, and never list it as the user's. Commit and push steps
follow [commit authorization](commit-authorization.md).

**Reason:** a listed step the agent could do, or one the user already decided, wastes the user's time and misstates what
blocks the work.

- **Followed:** every step handed to the user names why only the user can take it (their own access, their presence, or
  a new decision), and no handed step was already decided by the user or doable with the agent's own access.
- **Violated:** a handed step already has a decision recorded in the conversation, an approved plan, or a decision
  record, and the agent's own access and tools could carry it out.

The rule binds every agent, whenever it reports, lists, or asks for user steps, including status updates and final
messages.

**Enforcement:** unenforced by decision. No deterministic gate can read a conversation or its decision record, so the
check is agent judgement against the observations above.
