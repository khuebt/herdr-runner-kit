---
stage: delta-pack
title: Delta pack for an initiative
kind: report
requires: []
keep: true
outputs:
  - "{{if .PackScope}}{{.PackScope}}{{else}}handbook/product/initiatives/{{end}}"
---
Delta pack v{{.PackVersion}} of initiative {{.Initiative}} for live project {{.Project}}, from request {{.Epic}}: what the user reads before approving large work on a product that already runs in production. It describes the change against what is live today, not a new product, and the user approves it through the kit; you never decide that gate.

1. Check the branch first: `git -C {{.Root}} branch --show-current` must name a branch other than {{.DefaultBranch}}, the base branch that takes merged work only. When it names {{.DefaultBranch}} or nothing, write nothing and report needs-human asking the user to create a branch for the pack, named as branch.pattern in {{.Process}} says. Never switch, create or push a branch yourself.
2. Read the request: {{.RequestCard}} when HEAD holds it{{if .DraftCard}}, else the draft card its request runner wrote, {{.DraftCard}}{{end}}, and the user's fields below. Read the repository's rules (AGENTS.md, CLAUDE.md, CONTRIBUTING and the docs they link), {{.Process}}, and the handbook files that exist: architecture, decision records, risks, conventions.{{if .PreviousPack}} Read {{.PreviousPack}}, the version before this one: keep what still holds and say in the summary what changed and why.{{end}}
3. Run {{skill "ak:scout"}} "code, data, jobs, permissions and integrations that initiative {{.Initiative}} changes in {{.Project}}" to find what the change touches today. Read the code; change nothing but the pack.
4. Write {{.PackFile}} following the template below: the front matter with every field filled, then every section in order.
   - built-on is the commit of the base branch you wrote it against: the output of `git -C {{.Root}} rev-parse {{.DefaultBranch}}`.
   - Current state links to what exists, such as handbook/foundation/architecture.md#section, a decision record or {{.RequestCard}}; never copy their text.
   - Flag each phase whose paths match review.paths ({{.ReviewPaths}}) or that changes a schema or data as a risk.
   - The Phases section holds one yaml block and no other. Each phase is one ticket on its own branch, cut from {{.DefaultBranch}}: `id` (P1, P2 and so on, each once), `ticket` (a ticket key of the project, as jira.key in {{.Process}} says; use the keys the user gave, never invent one: when a phase has none yet, ask the user for the missing keys in one needs-human round), `title`, `dependsOn` (ids of other phases, no cycle), `branch` (one branch name, named as branch.pattern says, each once), `paths` (globs of the files it changes), `migration` (true when it changes a schema or data) `flag` (the feature flag that hides it, or "") and, only when the user asked for a phase to run on another model or effort, `agent` (`harness[:model[:effort]]`, as the `--agent` option of `spawn` takes it; leave it out otherwise).
   - Summarise in your own words. Never put secrets, credentials or personal contact details in the pack.
5. Parse the yaml block of Phases with a YAML parser and check it: unique ids, tickets and branches, ticket keys other than the epic {{.Epic}}, every dependsOn naming a phase once, no cycle, branch names git accepts (`git check-ref-format --branch <name>`) other than {{.DefaultBranch}}, and paths that are clean globs relative to the repository root (no leading /, no .., no braces), each once. Fix what fails: the kit checks the block again and refuses to approve a pack it rejects.
6. {{if .PackFlat}}The pack is the one file {{.PackFile}}; write nothing else next to it, as the repository's own checks may refuse other files in that folder.{{else}}The pack is pack.md. Write an HTML or PDF copy next to it only when the user's notes ask for one, with {{skill "ak:frontend-design"}}, self-contained and offline; keep it on this machine.{{end}}
Commit only {{.PackArtifact}} ("docs(initiative): {{.Initiative}} pack v{{.PackVersion}}") on the current branch, and report done with {{.PackFile}} as --output. In the summary, list the phases and the open questions, each with its options and the one you recommend, so the main session asks them in one round. You may write only {{.PackScope}}, and never edit a pack {{if .PackFlat}}file{{else}}folder{{end}} that is already committed: when the user requests changes in this session, write the next version in a new {{if .PackFlat}}file {{.PackScope}}{{else}}pack-v<n> folder under {{.InitiativeDir}}/{{end}}, one above the highest committed, commit only that {{if .PackFlat}}file{{else}}folder{{end}} and report again.

The pack template:
````markdown
---
initiative: {{.Initiative}}
epic: {{.Epic}}
version: {{.PackVersion}}
built-on: <commit of {{.DefaultBranch}} the pack was written against>
---
## Summary
The problem, the users, and what approving this pack commits to.

## Current state
Links only, no copied text: the architecture sections, decision records, risks and request cards this change builds on.

## Scope and out of scope
What the initiative changes, and what it leaves for later or for another request.

## Compatibility with the live release
APIs, data, permissions, UI, integrations and background jobs: what changes behaviour for today's users, and what stays compatible.

## Migration order
Each step in order (expand, backfill, switch, contract), and which steps run safely while the previous release is still deployed.

## Rollout
Feature flags, the deploy order, backups, and who switches each flag on.

## Rollback
For each phase: how the code, the flag and the data go back.

## Phases
```yaml
phases:
  - id: P1
    ticket: <ticket key>
    title: <one line>
    dependsOn: []
    branch: <branch name>
    paths: [<glob>]
    migration: false
    flag: ""
    # agent: <harness>[:<model>[:<effort>]]   (optional; omit to use the code kind's default)
```

## Risks and dependencies
Each with an owner and a mitigation.

## Open questions
Each with its options and the one you recommend.

## Docs affected
The handbook files and decision records this initiative will change.
````

{{.RequestFacts}}
