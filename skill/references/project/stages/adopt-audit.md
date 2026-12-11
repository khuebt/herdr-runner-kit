---
stage: adopt-audit
title: Audit a running repository for adoption
kind: report
requires: []
keep: true
nocommit: true
outputs: []
---
Adoption audit for project {{.Project}} in {{.Root}}: a repository that already runs in production, which the kit is about to adopt as a live project. Compare what its docs say about how the team works with what the repository really does, and propose a decision for each difference. This task is read-only: change, stage or commit nothing in the repository, install or update no dependency, and write only into the out folder your report rules name: audit.md, gaps.yaml and any notes of yours.
{{- if .BaseRef}}
{{if .Fresh.Remote}}The kit fetched the remote: the{{else}}No remote: the{{end}} base is {{.BaseRef}} at {{.BaseCommit}}{{if eq .HeadCommit .BaseCommit}}, which HEAD is{{else}}; HEAD is {{.HeadCommit}}, so describe {{.BaseCommit}} (git show {{.BaseCommit}}:<path>, git grep <pattern> {{.BaseCommit}}) and say in audit.md that the checkout differs{{end}}.{{if .Fresh.Stale}} The fetch failed: say {{.BaseRef}} may be stale.{{end}}
{{- end}}
1. Read the facts block at the end; the kit read them from git and file names. Then read the docs that say how the team works, those that exist: AGENTS.md, CLAUDE.md, WORKFLOW.md, CONTRIBUTING.md, README.md, {{.Process}} and the other files under handbook/, and the docs and CI files the facts list; run {{skill "ak:scout"}} "docs, scripts and CI that say how {{.Project}} is built, tested, reviewed, released and deployed" to find the rest, with its report written into your out folder or not at all: never under plans/ or anywhere else in the repository. Never open a file the facts list as secret-looking, nor any env, key or credential file.
2. Compare documented and actual for each item of the process checklist below{{if not .ProcessItems}} (no team size is recorded, so use the areas that follow){{end}}, and for: the base branch and branch naming, the commit format and ticket keys, pull requests and the merge style, releases, tags and the changelog, deploy, migrations and who approves them, CI checks and the secret scan, review rules, and who coordinates agent work. Cite the evidence of each claim: a path with a line, a commit, or a facts line.
3. Find the repository's own checks: the scripts of package.json, a Makefile, the CI steps. Run each one that is safe the way your runner rules say to run heavy commands, and write it in audit.md as the repository's own command, such as pnpm lint, never with a wrapper. Safe means it needs no secret, database, network service or deploy target, installs nothing and writes no tracked file; never run deploy, release, publish, migrate or seed scripts. Run `git status --porcelain` before and after: when a check changed the checkout, name the files in audit.md and change nothing back. Record each check as pass, fail (with the gist of the first failure) or could-not-run with the reason, such as "needs Postgres" or "dependencies not installed". They run at HEAD.
4. Write audit.md: a short summary; documented against actual for each area, with evidence; the checks, each pass, fail or could-not-run; the gaps by id with what each option would mean; and the places the docs leave to be filled in.
5. Write gaps.yaml as YAML, one entry per gap under the key `gaps`, in the order of audit.md, with exactly these fields:
   - `id`: A1, A2 and so on, each once.
   - `area`: the process checklist key the gap is about, such as release.process or ci.checks; else one short topic, such as deploy. At most 60 characters.
   - `documented`: what the docs say, or "nothing" when they say nothing. `actual`: what the repository does. `evidence`: the paths with lines, commits or facts lines that show it.
   - `options`: the ones that apply of `keep` (keep the repository's own way and record it), `move` (move new work to the standard way the process standard sets) and `skip` (record it as not applying).
   - `recommended`: one of those options.
   - `value`: what to record for the recommended option, such as the process value; copy it from the existing docs or the facts so nobody retypes it, and leave it empty for skip or when there is nothing to record. When `area` is a process key, give a value the process standard takes for it. The value is copied into the committed records, so describe how the team works without naming the kit, a runner, a task id or a path on this machine: "the lead coordinates agent work in one session", not the tool that does it.
   - A value the repository does not follow today, such as a documented hook no one installed, starts with `target:`; the kit records it as not in place yet with a backlog item, as for every `move`. Recommend `keep` only for what the repository really does. Merge two gaps about one thing, such as a migration approval relying on a backup another gap says is missing.
   - A file kept in place of a standard layout file, such as product/prerequisites-and-risks.md for handbook/product/risks.md, gets a gap whose `area` is the layout path, options [keep], recommended keep and the file's path as `value`, so no duplicate is made. Every path or glob in a value must match a file (git ls-files).
   - `human`: true when only the user may decide it: releases and deploys, branches that hold unreleased work, data, migrations and backups, security, and who coordinates agent work; else false.
   `documented`, `actual` and `evidence` cite sources by date and stage name, such as "process survey, 2026-12-11", never a runner task id or an out-folder path.
   Under a top-level key `checks`, list each safe check of step 3 that takes under a minute, at most 10, with `command` (the repository's own) and `result` (pass, fail or could-not-run): adopt finish runs them again and refuses one the adoption broke.
   Each text is one line of at most 300 characters, with no control characters, and the file is one YAML document. Never put a secret, credential or personal contact detail in either file: name where a secret is kept instead. At most 50 gaps; merge related ones.
6. Report done with audit.md and gaps.yaml as --output. In the summary, name how many gaps you found, which are for the user, and each check's result. The main session imports gaps.yaml into the project record; the user decides the gaps that are theirs, and a revision request arrives in this session.
{{- if .ProcessItems}}
The process checklist for a {{.Team}} team, one item per line:
{{.ProcessItems}}
{{- end}}
{{.Facts}}
