---
adopted-at: <commit of the base branch the adoption describes>
---
# Adoption baseline

What the repository was when the kit adopted it as a live project. Every line cites its evidence: a path with a line, a commit, a command and its output. Write "Cần bổ sung" where the repository does not tell.

## Adopt commit

_The commit of the base branch the adoption describes, with its date and subject, and the base branch._

## Version and tag

_The version the repository declares (package.json, a VERSION file or the like), the newest tag and git describe of the base branch, or "no tag"._

## Checks

_One row per check of the repository: command, result (pass, fail or could-not-run with the reason), duration, and the failures that were there before the adoption._

| Check | Result | Duration | Failing before adoption |
|---|---|---|---|

## CI

_The CI files, the jobs they run, on which branches and events, and what a merge waits for._

## Latest migration

_The migration folder, its newest migration with its commit and date, or "no migrations"._

## Decided gaps

_One row per gap the user decided keep or move: id, area, decision, the value recorded and where it is recorded._

| Gap | Area | Decision | Value | Recorded in |
|---|---|---|---|---|

## Skipped gaps

_One row per gap decided skip: id, area and why it does not apply._

| Gap | Area | Why it does not apply |
|---|---|---|

## Cần bổ sung

_Every place in the handbook still marked "Cần bổ sung", one line each: the file and section, and what is missing._
