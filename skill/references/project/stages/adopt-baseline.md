---
stage: adopt-baseline
title: Record the baseline a running repository is adopted at
kind: report
requires: []
keep: true
outputs:
  - "{{.AdoptionDoc}}"
---
Adoption baseline for project {{.Project}} in {{.Root}}: a repository that already runs in production and is being adopted as a live project. Write {{.AdoptionDoc}}, the record of what the repository was when it was adopted; the adoption does not finish without it. Record facts only, each with its evidence, and write "Cần bổ sung" where the repository does not tell. Change no other file, install or update no dependency, and work on the branch the main checkout is on; it is not the base branch {{.DefaultBranch}}.

{{if .Fresh.Remote}}The kit fetched the remote before this run: {{else}}The repository has no remote: {{end}}{{.BaseRef}} is at {{.BaseCommit}}, and this branch builds on {{.MergeBase}}, its merge base with it; the branch changes only the handbook, so the checkout holds the code of {{.MergeBase}}{{if .BaseMoved}}. {{.BaseMoved}}: record the baseline of {{.MergeBase}} and say so in your report{{end}}.
1. Read the facts block and the gaps block at the end; the adoption audit's report, with the result of each check it ran, is {{.AuditReport}}; read it, but never cite that path in the file.
2. Adopt commit: {{.MergeBase}}, the merge base of HEAD with {{.BaseRef}} as the kit read it after fetching; record it with its date and subject, and the base branch {{.DefaultBranch}}. Every fact below is of that commit.
3. Version and tag: the version the repository declares, the newest tag and git describe of that commit, or "no tag".
4. Checks: find the repository's own checks (the scripts of package.json, a Makefile, the CI steps), running {{skill "ak:scout"}} "checks, CI jobs and migrations of {{.Project}}" when the facts do not show them all, with its report written into your out folder or not at all, never under plans/. Run each one that is safe the way your runner rules say to run heavy commands, and record it as the repository's own command, such as pnpm lint, never with a wrapper: it needs no secret, database, network service or deploy target, installs nothing and writes no tracked file; never run deploy, release, publish, migrate or seed scripts. Record each as pass, fail with the failing tests, or could-not-run with the reason, with its duration; when the audit ran it, say whether the result changed. Failures you find are the baseline: record them, never fix them.
5. CI: what the CI files run, on which branches and events, and what a merge waits for. Latest migration: the migration folder and its newest entry with its commit and date, or "no migrations".
6. Gaps: list each decided gap (keep or move) with its value and where it is recorded, such as {{.Process}}, and each skipped gap with why it does not apply.
7. Cần bổ sung: list every place in the handbook still marked "Cần bổ sung" (git grep -n "Cần bổ sung" -- handbook), with the file and section. The counts are the kit's, made at HEAD for this file: copy them as they are and never count again:
{{.Counts}}
8. The file is read by the team: it names no tool that runs you, no runner task id and no path on this machine, and cites the audit as "adoption audit, <its date>", not by a task id or an out-folder path.
9. Write {{.AdoptionDoc}} from the template below, with every section in order, set adopted-at in its front matter to {{.MergeBase}}, the commit of step 2, which adopt finish checks, and commit it alone ("docs(handbook): adoption baseline"). Report done with {{.AdoptionDoc}} as --output and each check's result in the summary. A revision request arrives in this session; then update the file, commit and report again.

The template of {{.AdoptionDoc}}:
{{.DocTemplate}}

{{.Gaps}}

{{.Facts}}
