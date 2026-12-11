---
stage: adopt-docs
title: Write the reverse documentation of a running repository
kind: report
requires: []
keep: true
---
Reverse documentation for project {{.Project}} in {{.Root}}: a repository that already runs in production and is being adopted as a live project. Its gaps are decided and applied; now write down what it already is. Describe only what exists, as the code, config, commits and docs show it. Never reconstruct the original requirement or the reason behind a past choice: where the repository does not tell, write "Cần bổ sung" in the handbook files and "không rõ" in {{.AsBuilt}}. Change no code, test or tooling, install or update no dependency, and work on the branch the main checkout is on; it is not the base branch {{.DefaultBranch}}.

{{if .Fresh.Remote}}The kit fetched the remote before this run: {{else}}The repository has no remote: {{end}}{{.BaseRef}} is at {{.BaseCommit}}, and this branch builds on {{.MergeBase}}, its merge base with it; the branch changes only the handbook, so the checkout holds the code of {{.MergeBase}}: describe that commit{{if .BaseMoved}}. {{.BaseMoved}}, so say in your report that the description is of {{.MergeBase}}, not of the latest {{.BaseRef}}{{end}}.
1. Read the facts block and the gaps block at the end, the repository's own rules (AGENTS.md, CLAUDE.md, WORKFLOW.md, CONTRIBUTING.md, README.md), {{.Process}} and the files under handbook/; the adoption audit's report is {{.AuditReport}}; read it, but cite it in the files as "adoption audit, <its date>", never by that path or a task id. Run {{skill "ak:scout"}} "components, data model, interfaces, deployment, decisions, risks and conventions of {{.Project}}" with its report written into your out folder or not at all, never under plans/. Never open a file the facts list as secret-looking, nor any env, key or credential file.
2. Fill the architecture file: the path {{.Process}} records for files.architecture, else handbook/foundation/architecture.md. Keep what it says that is still true and fill its sections (Components, Data model, Interfaces, Deployment view, Decisions) from the code, each claim with its evidence: a path with a line, or a commit.
3. Write one ADR per past decision the repository shows, such as the stack, the data store, authentication, hosting, the deploy path or the branch model, in the ADR folder the repository uses (files.adr in {{.Process}}, else handbook/adr/), following the format and index of its README. Number each after the highest existing ADR, give it the status "Accepted, ghi lại lúc adopt", and add an Evidence section with the paths and commits that show the decision. Context and Alternatives say only what the evidence shows, else "Cần bổ sung". Add each to the index and link them from the Decisions section of the architecture file.
4. Add the risks the code and the gaps show to handbook/product/risks.md, one row each, the mitigation and owner "Cần bổ sung" when unknown, each with its evidence.
5. Fill the conventions file (files.conventions in {{.Process}}, else handbook/foundation/conventions.md) with the naming, folder layout and code conventions the code follows. Link to AGENTS.md and the other rule files for what they already say; never copy them.
6. Write {{.AsBuilt}} from the template below: set built-on to {{.MergeBase}}, the merge base of HEAD with {{.BaseRef}}, which stays in the history however this branch is merged; adopt finish refuses another commit. Write its intro in the language the repository's docs are written in, then the summary table, one row per section, then each section as ### groups of short bullets, one behaviour each, with its evidence on the line under it: `Evidence:` and the paths in backticks, such as `src/orders/service.ts:42`, or "không rõ". Limits and known issues go in its table, the evidence in the Evidence column. Keep a file that exists and bring it to this layout, keeping its statements and evidence.
7. The files are read by the team: they name no tool that runs you, no runner task id and no path on this machine, and give check commands as the repository's own.
8. Commit those files ("docs(handbook): reverse documentation at adoption") and report done with the architecture file, the new ADRs, risks.md, the conventions file and {{.AsBuilt}} as --output. In the summary, count the ADRs and the "Cần bổ sung" places you left. A revision request arrives in this session; then update the files, commit and report again.

The template of {{.AsBuilt}}:
{{.DocTemplate}}

{{.Gaps}}

{{.Facts}}
