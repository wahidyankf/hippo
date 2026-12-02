# Production Data Access

An agent never connects to, queries, inspects, or changes a production database or other production data store directly.
This holds for a direct connection, a client command, an ORM, a script, and a database or MCP tool, and it holds for a
read-only query.

Production is where real data lives, and an agent cannot undo a mistake there. A human who reviews a query before
running it keeps the one check that matters.

## What an Agent May Do

For production, the only permitted agent output is the query or command text, plus one line saying what it does and what
result to paste back. A human reviews that text and runs it manually.

## What Is Not Production

Local databases, test databases, and ephemeral databases the agent created for the task are not production. An agent may
use them freely. When it is unclear which kind a store is, treat it as production.

## Not Covered

This rule limits only an agent's direct access to a production database or data store. It does not cover release or
deploy tooling the user has authorized (including its migration and convergence steps), health, readiness, and revision
probes, or local data such as a vault, local files, and local, test, and agent-created ephemeral databases.

## Violation and Compliance

A violation is any agent-run command or tool call that opens a direct connection to a production store. The rule was
followed when the transcript shows query text handed to the human and no direct connection.

## Enforcement

No gate checks this rule. It depends on the agent's attention and on review of the transcript.
