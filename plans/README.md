# Plans

A plan is a working record. It says why work exists, what it will change, and what will prove it finished. It is not a
description of the tool: [`specs/`](../specs/README.md) is, and where a plan and a specification disagree the
specification is right and the plan is a record of what someone once intended.

Most work here needs no plan. One delivery unit, one pull request, done. A plan earns its cost when work spans several
units or several sessions, or when the decision behind it is one a reader will later want the argument for. Writing one
requires an explicit request, except a defect filed under [upstream tool defects][at-594afdc-upstream-tool-defects]; see
the [plans convention][at-594afdc-plans].

## The Stages

A plan moves through four stage folders, from a sketched idea through two formal stages to a finished record.

```mermaid
flowchart TD
    accTitle: Plan lifecycle stages
    accDescr: A plan moves one way from ideas to done and is never copied between stages.

    Ideas["ideas<br/>sketch"] --> Backlog["backlog<br/>formal"]
    Backlog --> InProgress["in-progress<br/>formal"]
    InProgress --> Done["done<br/>record"]

    classDef idea fill:#CC78BC,stroke:#000000,color:#000000,stroke-width:2px
    classDef queued fill:#DE8F05,stroke:#000000,color:#000000,stroke-width:2px
    classDef active fill:#0173B2,stroke:#000000,color:#FFFFFF,stroke-width:2px
    classDef complete fill:#029E73,stroke:#000000,color:#000000,stroke-width:2px
    class Ideas idea
    class Backlog queued
    class InProgress active
    class Done complete
    classDef default fill:#FFFFFF,stroke:#000000,color:#000000
```

`ideas/` holds two-pagers that are still arguments. `backlog/` and `in-progress/` hold formal plans, queued and running.
`done/` holds the delivery record under the date it completed.

A plan occupies exactly one stage. It is moved between them and never copied, because two folders describing the same
work will disagree, and nothing says which one is current.

## What This Repository Plans

Work it can deliver by itself. A plan whose delivery would change another repository is planned where that work is
coordinated, and reaches this one as its own change carrying its own evidence — the same boundary [rules
propagation][at-594afdc-rules-propagation] draws for a rule. Planning a sibling's change from here would be the blind
propagation that document exists to prevent.

## Directory Map

- [Backlog](backlog/README.md) holds complete plans that are ready and not started.
- [Done](done/README.md) holds completed plans as dated delivery records.
- [Ideas](ideas/README.md) holds two-pager briefs, grouped by urgency and importance.
- [In progress](in-progress/README.md) holds the plans being executed now.

## Plan Order

No live plans: `backlog/` and `in-progress/` are both empty. The legend stays so the convention is visible where plans
will appear. The graph is updated in the same change that moves, adds, or removes a plan, per [Plan-Order
Graph][at-594afdc-012-plan-order-graph].

Legend: 🔜 blue = backlog; 🏗️ teal = in progress. Hexagon credentialed-machine steps do not apply here.

[at-594afdc-upstream-tool-defects]:
  https://github.com/wahidyankf/hippo/blob/594afdc2e905cf07e2806a0da7695fc0f7743e9e/repo-governance/development/upstream-tool-defects.md
[at-594afdc-plans]:
  https://github.com/wahidyankf/hippo/blob/594afdc2e905cf07e2806a0da7695fc0f7743e9e/repo-governance/conventions/plans.md
[at-594afdc-rules-propagation]:
  https://github.com/wahidyankf/hippo/blob/594afdc2e905cf07e2806a0da7695fc0f7743e9e/repo-governance/workflows/quality/rules-propagation.md
[at-594afdc-012-plan-order-graph]:
  https://github.com/wahidyankf/hippo/blob/594afdc2e905cf07e2806a0da7695fc0f7743e9e/repo-governance/conventions/plans/012-plan-order-graph.md
