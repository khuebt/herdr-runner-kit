# State model

This page is for contributors. It lists every piece of lifecycle state the kit persists, who may change it, and the rules it must keep. `runner.CheckInvariants` checks the rules on a snapshot of the store, under the names used here as headings; a change that touches a writer below should keep every rule it names.

`<S>` is the state folder: `HRK_STATE_DIR`, or by default `${XDG_STATE_HOME:-~/.local/state}/herdr-runner-kit`.

## Entities

| Entity | Stored in | States or key fields | Read or validated by |
|---|---|---|---|
| Task | `<S>/tasks/<id>/task.json`, written by `Store.Update` under `tasks/<id>/task.lock` | `queued`, `held`, `starting`, `running`, `needs-human`, `done`, `failed`, `stopped`; done, failed and stopped are terminal | `Store.Get`; `Store.Transition` never leaves a terminal status, `Store.Update` does not check |
| Task links | the same file | `after` (the only edge a follow-up walks), `checkoutOf`, `fixupOf`, `review.of`, `project` and `stage` (`<M>/<node>` for a milestone step), `ticket` (a ticket key from `spawn --ticket`; spawn refuses it without a project or when it is not a key such as `ABC-123`), `node.{id,type,title,dependsOn,paths}` (optional, written by `chain` and `initiative run` after spawn; type `phase` for an initiative's phase), `worktree.{branch,base,path,branchCreated,removed,branchDeleted,offered,mergedTip,olderMergedTips}` | spawn does not check that linked tasks exist; `pendingParents` fails on a missing one |
| Task id sequence | `<S>/seq` under `seq.lock` | a counter | `Store.nextID` |
| Event log | `<S>/events.jsonl`, appended under a flock on the log | one JSON line per event | `ReadEventsSince` |
| Cursor | `<S>/cursor-<name>`, a byte offset; `wait` holds `cursor-<name>.lock` without blocking | offset | `InitCursor` |
| Offered mark | `<S>/offered-<name>`, JSON: log `offset`, main `transcript` and its `size` | how far the Stop hook offered news for a wake without delivering it; the next hook keeps it only if the transcript shows the wake, then the next offer starts there, while the fetch still starts at the cursor | `SaveOffered` |
| Main session markers | `<S>/main-sessions`, `<S>/main-parked` (background job to the main it was parked from), `<S>/main-projects-<hash>`, `<S>/main-active-<cursor>` | lists and mtimes | |
| Stop hook lease | `<S>/cursor-<cursor>-lease.lock`, held without blocking by the Stop hook that serves the main, for as long as it runs; Stop hooks of earlier versions took `cursor-<cursor>-gc.lock` only while idle, and new hooks leave that file alone | the holder's name and PID; a newer hook asks the holder to exit with `SIGUSR2` and waits until the kernel frees the lock | `takeLease` |
| Cleanup mark | `<S>/<hash>-cleanup` mtime under `cursor-<hash>-cleanup.lock` | time of the last check | |
| Plan run | no file of its own: the task fields `plan`, `phase`, `phaseStart`, `phaseCheck`, `review` and `fixupOf`; the `status:` line of `plan.md` and of each phase file; the marker `<S>/plans/plan-<hash>.done` | a phase is done when its newest task is done (`PhaseDone`) | `planrun.Read` |
| Project registry | `<S>/projects.json` under `projects.lock` | reserved, committed | `CheckProjectName` |
| Project record | `<S>/projects/<name>/record.json` under `<S>/project-locks/<name>/record.lock` | gates, milestones, changes, backlog, dependencies, `team` (`solo`, `small`, `large` or unset), `handbook` (the handbook layout version the project adopted, 0 or unset when it has not), `mode` (`live`, or unset for a project discovered from a brief), `adoption`, `requests` (manifest version 7), `initiatives` (manifest version 8; their `closed` day, version 9), `pending` | `project.Load`, `Record.Validate` (which does not check milestone, change or backlog statuses) |
| Adoption | `record.adoption` (manifest version 6 added `imported` and `gaps`, and the kit-state-only `auditTask` and `auditReport`, which are never committed) | `gaps`, `imported`, and `auditTask` and `auditReport` (the `adopt-audit` task the last imported file came from and the time of its done report then, empty for a file from no task) while the adoption is under way, and `checks`, the repository's quick checks the audit listed (`command`, `result`), kept at import in kit state only and run by `adopt finish --run-checks`; then `commit` and `at`, set together when the project goes live: `commit` is the merge base of HEAD with `<remote>/<base>`, which survives a squash merge of the adoption branch. The base commit each step read is not a field: the audit, `adopt-docs` and `adopt-baseline` runs, `adopt apply` and `adopt finish` write it into their decision entries as `(base origin/main at <sha12>)`, or `(base origin/main at <sha12>, possibly stale)` after a failed fetch, which is not counted from, which `MovedSince` reads to say how far the base moved since; the manifest version is unchanged. A live record's committed snapshot leaves out `tagFormat` and an unset `type` (`unknown`), and `ParseSnapshot` fills both defaults back | `Record.Validate`: a live record has `commit` and `at`, a record that is not live has neither, and a live record has no undecided gap |
| Adoption gap | `record.adoption.gaps[]`, imported from the `gaps.yaml` an `adopt-audit` runner writes in its out folder | `id`, `area`, `documented`, `actual`, `evidence`, `options` (`keep`, `move`, `skip`), `recommended`, `proposed` (the file's `value`, never changed by a decision), `human`, and once decided `choice`, `value` (empty records nothing) and `at` | `ParseGaps` on import (one YAML document, fields, bounds, control characters, secrets, a value `process set` takes when `area` is a process key); `checkGaps` in `Record.Validate`: ids unique, options valid, the recommendation and the choice among them, no proposal for a recommended skip, `choice` and `at` set together, a value only with a choice and none for a skip |
| Request | `record.requests[]`, by ticket key, on a live project | `key`, `title`, `class` (`small`, `medium`, `large`, `scope`), `route` (`fix`, `code+review`, `initiative:<slug>`), `initiative`, `status` (`intake`, `ready`, `in-progress`, `in-review`, `merged`, `released`, `backlog`, `rejected`), `source`, `opened`, `branch`, `release` (`version` and `date`, set by `release notes` on a released request; optional and omitted when empty, so it came without a new manifest version and a record or snapshot without it reads as before, while a binary built before the field refuses a record that holds it as an unknown field), and `tasks[]`, its runners' ids, with `checkoutHead`, `checkoutState` and `checkoutWarning`, the main checkout's HEAD and status hash at the request runner's spawn and how they changed by its report, and `starting`, the claim of a `request start` under way, all kept in kit state only, never in the snapshot. `starting` is optional and omitted when empty, so it came without a new manifest version | `Record.Validate`: each key a ticket key held once, each status, class, route and initiative slug one the kit knows, and a `release` only on a released request, with a version `release notes` takes and a day |
| Initiative | `record.initiatives[]`, by slug, on a live project | `slug`, `epic` (the ticket key of the request it came from), `title`, `opened`, `gate` (a gate outcome whose `content` is the tree id of the decided `pack-v<n>` folder), `reapproval` (set by a request of class `scope` for it, its reason naming each such request; cleared by a new approval, or once every such request is rejected, put in the backlog or dropped), `closed` (the time `initiative close` found every phase merged; manifest version 9), and `tasks[]`, its delta-pack runners' ids, kept in kit state only, never in the snapshot | `Record.Validate`: each slug and epic held once, the slug valid, the epic a ticket key, the gate's status one the kit knows and never waived, and a closed initiative approved with no re-approval waiting |
| Phase request | a `record.requests[]` entry that names an initiative and takes its route `initiative:<slug>`, neither its epic nor of class `scope` (`IsPhaseRequest`) | as any request; recorded by `initiative run` for a phase's ticket, with its runners in `tasks[]` | `checkPhaseRequest` before a phase runs |
| Phase card | `<S>/projects/<name>/phase-cards/<KEY>.md`, written by `initiative run` for a phase whose ticket has no draft card of its request runner, from `skill/references/project/phase-card.md` | the request card the phase's runner commits first | `checkNoSecrets` |
| Delta pack | `handbook/product/initiatives/<slug>/pack-v<n>/pack.md` by default, or `<files.initiatives>/<slug>-pack-v<n>.md` when that process key is set, in the project repository, read at HEAD | front matter `initiative`, `epic`, `version`, `built-on`; the yaml block of its `## Phases` section: `phases[]` with `id`, `ticket`, `title`, `dependsOn`, `branch`, `paths`, `migration`, `flag`, `agent` (optional) | `ParseDeltaPack` at `initiative approve` and `initiative status`: front matter matching the initiative and the folder's version, phase ids, tickets and branches unique, tickets matching `jira.key` and not the epic, branches by `CheckBranchName` and not the base branch, `dependsOn` without repeats and by `checkGraph`, `paths` by `checkGlobList`, `agent` by `task.ParseAgentSpec`. The gate's approval holds only while HEAD holds the decided folder (or the configured flat file): renamed or deleted, it counts as changed (`ReadInitiativeGate`) |
| Request brief | `<request-dir>/original/<KEY>/brief<ext>` in the project repository, git-ignored through the repository's `info/exclude` and checked with `git check-ignore` before it is written; refused through a symbolic link or over files an earlier attempt left; never committed | the original brief: a file's bytes as they are, stdin trimmed with a trailing newline | `OpenRequest` |
| Request card | `<request-dir>/<KEY>.md` in the project repository (`files.requests`, default `handbook/product/requests`; existing default cards stay readable), committed with the request's work, or by `request sync` for a request in backlog or rejected | front matter and sections of the card template; `release notes` reads its Changelog line section as committed at HEAD | `cardChangelog`, and for every card `request sync` commits, its `key` and the secret and contact checks |
| Changelog | `files.changelog`, else `CHANGELOG.md`, in the project repository; on a live project written only by `release notes`, never when `release.notes` names the repository's own tool | one `## <version> — <day>` block per release, newest first, without ticket keys or internal lines | `prependRelease` |
| Milestone | `record.milestones[]` | `planned`, `in-progress`, `done`; `tag`, `plannedTag`, `patches`, `closed`, `branch`, `features`, `released`, `roadmapUpdate` | `findMilestone` |
| Roadmap block | `discovery/roadmap-proposal.md` and `milestones/<M>/roadmap-update.md` in the project repository, read at HEAD | a yaml block | `ParseBlock`, `checkMilestones` |
| Milestone plan | `milestones/<M>/plan.md` in the project repository, read again at HEAD by every `chain` | nodes with `dependsOn`, `branch` and `paths` | `ReadPlan`, `chainNodes`, `checkGraph` |
| Chain mapping | not stored: the newest task of stage `<M>/<node>` is that node's runner | | `PlanChain` |
| Phase mapping | not stored: the newest task carrying a phase's ticket, outside any stage, that is not a review and recorded a `phase` node, is that phase's runner | | `PlanPhases` |
| Change request, backlog item, dependency | `record.changes[]`, `backlog[]`, `dependencies[]` | change `open`, `now`, `next`, `backlog`, `rejected`; backlog `open`, `planned`, `superseded` | `DecideChange` |
| Merged tip | `worktree.mergedTip` and `olderMergedTips` on the task, and the refs `refs/hrk/merged/<id>[-<sha>]` | | `Worktree.AddMergedTip` |
| Process standard | `handbook/foundation/process.md` in the project repository, written and committed alone by `process set` under the project's `checkout` lock, read at HEAD | `values` in its front matter | `ParseProcess`, `CheckProcess`, `RequireProcess` (spec approval, M0 start, `adopt finish`) |
| Adoption baseline | `handbook/product/adoption.md` in the project repository, written and committed by the `adopt-baseline` runner on the adoption branch, read at HEAD | `adopted-at` in its front matter, the merge base of HEAD with `<remote>/<base>`, then fixed sections; no template placeholder left; last committed no earlier than the latest gap decision | `baselineError` (`adopt finish`), `Report.ReadAdoption` |
| As-built description | `handbook/product/as-built.md` in the project repository, written by the `adopt-docs` runner and kept by the runners of a live project, read at HEAD | `built-on` in its front matter, the merge base with `<remote>/<base>` (checked by `adopt finish`); per `## ` section the paths and globs after `Evidence:`, a document several sections cite standing only for the sections with no narrower evidence; compared from the commit that last changed it | `ParseAsBuilt`, `CheckAsBuilt` (`adopt stale`, `project status`) |
| Rendered snapshot | `handbook/product/{project.md,decisions.md,backlog.md,roadmap.md}`, each opening with the tool-neutral header `<!-- Generated from the project record. Do not edit by hand. -->` (earlier releases wrote one naming the kit; a records commit regenerates an existing file only when it carries either header, and the next render replaces the old one) and showing decision lines without the task ids the record keeps and adoption gaps without the audit's own text, committed only at commit points, and on a live project never while the main checkout is on its base branch or a detached HEAD, nor while the base branch is unknown or `branch.base` is unusable (`checkLiveBase`); the base is read from the `process.md` committed at the checked-out HEAD, so a `branch.base` recorded on a branch protects the base once that commit is merged into it; `process set` also refuses on the base its committed values give, unless that one is unknown or unusable; a live project's records are committed by `request sync`, `release notes` and `adopt finish` | | only `project.md` is read back, by `Register` |

## Task transitions

"Guarded" means `Store.Transition` or `Store.SetStatus`, which never leave a terminal status. "Raw" means `Store.Update` setting the status itself. The last column says what the site does with the tasks that wait for this one.

| Site | From → to | Write | Waiting children |
|---|---|---|---|
| `Spawn` | new → queued, with its worktree in the same first write | `Store.CreateWith` | settles the new task once it exists |
| `Spawn` | new → failed, when the branch is taken | `Store.CreateWith` | none |
| `Spawn` | queued → held (human gate, no pending parent) | guarded | none |
| `beginLaunch` | queued, held → starting | guarded | none |
| `launch` | starting, needs-human → running, once the first prompt is typed | guarded; stops before the prompt when the task ended meanwhile | none |
| `waitForHuman` | starting ↔ needs-human, on a startup dialog | guarded | none |
| `report` | starting, running, needs-human → done, failed, needs-human | raw, refuses a terminal or waiting task | starts the detached follow-up (`StartAfter`, `hrk __after`), even when the event write fails |
| `Settle` | queued → starting, held, or done for a needless fixup; queued, held → failed | guarded | settles its own children when it fails the task |
| `skipFixup`, from `Settle` | queued → done, when the final review passed | guarded | plan-done in the same follow-up, and a follow-up of its own for what waits on the fixup |
| `Send` | done, failed → running (reopen) | raw | none |
| `Answer` | needs-human → running | guarded | none |
| `Stop` | any live → stopped | guarded | `ended` |
| `failLost` | running, needs-human → failed | guarded | `ended` |
| `fail`, called by `Launch`, `startLauncher`, `agentGone`, `CheckLaunch`, `relaunch` and `claimSwitch` | any live → failed | guarded | `ended` |
| `claimSwitch` | running, needs-human → starting, for a usage-limit fallback | raw, checks the status it read | none |
| `Handoff` | running → starting | raw, checks the status it read | none |

`Send` reopening a done or failed task is the only way out of a terminal status. Every other writer either moves a status through `Store.Transition`, which never leaves a terminal one, or checks the status it read under the task lock.

### The settle step

`Settle` (`internal/runner/report.go`) decides one waiting task from its parents in the store, and is the only code that does:

- A parent that failed, was stopped or does not exist fails the task, from queued or held, and settles the tasks that wait on it in turn.
- Once every parent is done, a queued task starts through a detached launcher, is held for release (the human gate, or a plan phase whose check holds), or, as a fixup the final review passed, is closed as done.
- Otherwise it changes nothing.

Each move is a guarded transition from queued, or held for a failure, so any number of callers may settle the same task, and a task starts at most once. They are:

- the follow-up of a parent that reported done (`startDependents`, which launches what it starts in its own process) or failed;
- `ended`, after `fail`, `Stop` and `failLost`: it settles the waiting children at once, and gives a plan task the detached follow-up, which checks whether the plan is done. That check never runs in the caller, because `plan run` holds the plan's lock while it spawns, and a spawn can fail a task;
- `Spawn`, once more after the task exists, for a parent that finished while spawn ran;
- the wait backstop's sweep, `SettleWaiting`, once a minute: it settles every task `waiting-task-has-a-path` finds stuck and emits plan-done for every run `plan-run-finishes` finds finished without it, leaving what finished within `SettleWindow` (2 minutes) to the follow-up on its way. A follow-up a crash or a reboot lost is recovered at the next `wait` that still has a live task.

A waiting task leaves only through `Settle`, `release` of a held task, or `stop`.

### The launcher and stop

The launcher's own writes (`launchUpdate`) notice a task that ended while it worked, such as one stopped before its pane was recorded. The launch records the tab it opened, types no prompt, and closes the runner through `closeRunner`.

A launcher that waits on a startup dialog the user must answer looks at the task every 5 seconds (`awaitAnswer`, `waitScreenClears`), so it returns within that time of a stop and quits the agent itself. Stop quits the agent with Ctrl+C, which is the exit of such a dialog; an agent herdr does not see, still starting or lost, gets the keys through the pane, up to three times, while a process other than the shell holds the pane's terminal. That is a best effort for a tab runner, whose closed tab ends what holds the pane; a worktree runner's stop fails when it does not work. Either way `stopped-gets-no-agent` holds: no agent outlives a stop.

### Unreported turns

`Unreported` counts the turns since the last report, `send` or `answer` that ended without a report; those reset it, and so does a fallback or handoff. The turn-end hook adds one per such turn, and the progress watcher (`checkIdle`) adds one for an agent idle at its prompt for `stallAfter`, under a check that the count and the running status did not change since it read them. The watcher raises it for a nudge only once the nudge was typed. The first step is a nudge; the second is news (`turn-ended-unreported` from a turn end, `stalled` from the watcher), and nothing follows until a reset. The count changes no status.

`Background` holds what the last Claude turn end's hook listed: background work still running or not, nil when the hook had no list. Each turn end the kit handles rewrites it, and it is cleared wherever `Unreported` is reset. Only `checkIdle` reads it, to stretch the idle bound.

### Other lifecycle fields

| Field | Written by |
|---|---|
| `after` | `newTask`, once; `milestone chain` replaces a stale waiting runner instead of relinking it |
| `worktree` | `Spawn`, in the task's first write, also on a task that failed because its branch was taken; that task records the branch without owning it |
| `worktree.base` | `Spawn`; `Settle` fills an empty base from the single parent's branch when it starts or holds the task, or from the default branch once cleanup deleted that branch as merged; a parent branch deleted unmerged fails the task |
| `worktree.path`, `branchCreated` | `launch` and the worktree it creates |
| `worktree.removed`, `branchDeleted`, `offered` | cleanup (`Cleanup`, `NoticeCleanable`) and `closeRunner`; never cleared, not even by a `send` reopen |
| `worktree.mergedTip` | `recordMergedTips` in cleanup, and `FinishMilestone` |

## Milestone and project transitions

| Entity | From → to | Site | Guard | Command |
|---|---|---|---|---|
| Milestone | none → planned | `applyRoadmap`, `adoptRoadmap`, `EditMilestone` | Valid roadmap order | `approve pack`, `milestone start` with a waived pack, `milestone done` with a roadmap update, `milestone add` |
| Milestone | planned → in-progress | `StartMilestone` | gates pass, no re-approval pending, none in progress, the one before is done | `milestone start` |
| Milestone | in-progress → done | `FinishMilestone` | still in progress, close runner done and not stale (not needed with `--external`, which needs `--merged-commit` and is refused while the close runner is unfinished), tag free or, with `--external`, on the merged commit, main checkout clean, merge found | `milestone done` |
| Milestone | done → in-progress | `ReopenMilestone` | `checkReopen`, tag not on origin | `milestone reopen` |
| Milestone | done → in-progress | `undoDone`, which restores each milestone still as `done` wrote it and keeps one another command changed since | none | `milestone done` when the records commit fails |
| Done milestone features | duplicates dropped | `healMoved` on every `Load` | none | any command |
| Adoption gaps | imported, replacing the earlier ones; a decision of an unchanged gap is kept; `auditTask` and `auditReport` set from the task whose out folder holds the file or whose report names it (`AuditTaskFor`) | `ImportGaps` | not live or graduated; `ParseGaps` | `adopt decide --import-gaps` |
| Adoption gap | undecided → decided, or decided again | `DecideGaps` | not live or graduated; the gap exists and offers the option; the value passes the checks of `process set`; `--accept-recommended` only with no gap for the user undecided; all or nothing | `adopt decide --stdin`, `--accept-recommended` |
| Process values of decided gaps | committed with `process set`, then the handbook layout with `handbook apply` | `ApplyAdoption` | not live or graduated; gaps imported, the newest audit's imported, none undecided, no audit running, no two gaps with different values for one key; team size set; checkout not busy, base branch known (committed and about to be recorded), not on a shared branch (`main`, `master`, `develop`, `development`, `release/*` and those `branch.protection`, `branch.model` and `release.branch-pattern` name) and not detached; the fetch of the base's remote succeeded unless `--allow-stale-refs`; a dry run writes nothing. A target gap (`move`, or `keep` with a `target:` value) adds a backlog item `adoption gap <id> (<area>): ...; not in place yet` | `adopt apply` |
| Project mode | none → live | `AdoptFinish` | registered, not live or graduated, the newest `adopt-audit` task, once done, is the last import's `auditTask` with no done report after `auditReport` (`PendingAudit`), no gap undecided, process standard misses no required item as a live project reads it, HEAD holds `handbook/product/adoption.md`, no milestone in progress, no runner of a stage a live project refuses is live, checkout not busy, base branch known, not on a shared branch and not detached; the fetch of the base's remote succeeded unless `--allow-stale-refs`; `adopted-at` and `built-on` are the merge base with `<remote>/<base>`; every `review.paths` glob and `files.*` path matches a file at HEAD; no quick check of the audit's `checks:` passes at the merge base and fails at HEAD; planned milestones stay as they are | `adopt finish` |
| Live project | records committed again (`docs(project): update records` for pending changes, the adoption message when the committed snapshot is not live yet) | `recommitAdoption` | live, with changes pending or a committed snapshot that is not live; checkout not busy, base branch known, not on it and not detached | `adopt finish` |
| Gate | open → approved, changes-requested, rejected | `Decide` | `checkNew`, `checkOrder` | `approve`, `changes`, `reject` |
| Change request | open → now, next, backlog, rejected | `DecideChange` | once only | `cr decide` |
| Backlog item | open → planned | `ApplyBacklogMoves` | | `milestone chain` |
| Backlog item | open → planned, to a request key; back to open | `OpenRequest`; `DropRequest` | the item is open; the drop only when the request has no runner | `project request --from B<n>`; a request runner that fails to start |
| Backlog item of an adoption target | open → superseded | `ApplyAdoption` | an open item `adoption gap <id> (<area>): ...; not in place yet` whose gap is no longer decided so, such as after a second audit | `adopt apply` |
| Request | none → intake | `OpenRequest` | live project, key a ticket key matching `jira.key` when recorded and new to the record, title and source free of secrets and contact details, brief git-ignored before it is written | `project request` |
| Request | intake → removed | `DropRequest` | no runner recorded for it | `project request` when its runner fails to start |
| Request | intake, ready, backlog, rejected, in-progress, in-review → ready, backlog, rejected; ready, in-progress, in-review → merged; merged → released | `SetRequest` | live project, not already at that status, no runner of its work at work; class and route only with ready; ready needs a class and a route (a large request an initiative route, a scope request its own initiative's) and a request runner that has reported; rejected needs a note; clears `starting`. A scope request set backlog or rejected leaves its initiative's re-approval (`releaseInitiative`), and made ready again from there reopens it | `project request set` |
| Request | none → intake, reopening an initiative's gate | `OpenRequest` with class `scope` | the initiative is recorded and its gate approved | `project request --class scope --initiative <slug>` |
| Initiative | none → recorded | `OpenInitiative` | live project; the request `ready` or `in-progress` on route `initiative:<slug>`; the slug and the request not tied to another; no delta-pack runner of the initiative unfinished; main checkout on a branch other than the base | `project initiative pack` |
| Initiative | recorded → removed | `DropInitiative` | recorded by the failed call, no runner and no outcome | `project initiative pack` when its runner fails to start |
| Initiative gate | open → approved, changes-requested, rejected | `DecideInitiative` | `checkNewOutcome` on the highest committed pack and its tree id; `approve` needs a pack `ParseDeltaPack` accepts; `--by` given; `reject` needs a note | `project initiative approve`, `changes`, `reject` |
| Initiative gate | approved → reopened (derived) | `reopenInitiative` sets `reapproval`; an approval of a later version clears it | the gate approved | `project request --class scope`, `project request set ready` making a request `scope` |
| Request | intake (request runner done), ready, in-progress and in-review (work runner ended) → in-progress, with class, route, branch and `starting`; back to where it was | `StartRequest`; `UndoRequestStart` | live project; no `starting` claim held; no unended runner carrying the ticket that the request does not record; not large and not on an initiative route; a class and a route; a draft card that is found, not empty, at most 256 KiB and free of secrets; a branch name the kit can fill or `--branch`, not an existing branch; base branch known; no fix kind with a review. The undo only when `starting` is still its own claim; `SetRequestWork` clears it | `project request start`; its runner fails to start |
| Request | in-progress → in-review | `RequestWorkDone` | the done task carries the request's ticket, is its latest task and is not its request runner or a review | the work runner's done report |
| Request | in-review → merged | `RequestWorkMerged` | the done work runner, the request's latest task, has a branch cleanup's check finds merged into origin's default branch, or into `origin/<base>` when the branch was cut from another base, and the merged commit holds the request's card | `wait`'s cleanup check, `cleanup` |
| Live project | records committed with the cards of the requests in backlog or rejected, a request runner's draft copied when the checkout has no card (`docs(project): sync requests`) | `SyncRequests` | live; checkout not busy, base branch known, not on it and not detached; every such request has a card or a draft, a draft is a regular file in its runner's out folder, and every card names its key and holds no secret or contact details | `request sync` |
| Request | merged → released, recording its `release` (version and day), which the backlog's Released column reads, with the decision `released <version> dated <day>: <n> request(s)`; merged itself comes from `RequestWorkMerged` (cleanup's merged check) or from `request set <KEY> merged` | `ReleaseNotes` | live; at least one merged request, each with a changelog line in its card committed at HEAD, no line left with a ticket key or only keys; version not released before (`v1.3.0`, `V1.3.0` and `1.3.0` alike); unless `release.notes` names the repository's own tool, also checkout not busy, base branch known, not on it and not detached, changelog a markdown file of its own, not ignored, without local changes and without a heading for the version, all checked before anything is written; the changelog block and the rendered records are committed together (`docs(changelog): release notes for <version>`), and the release is recorded only after that commit; a failure before it puts the changelog and the rendered records back as HEAD has them | `release notes` |
| Request | none, intake, ready, backlog, in-progress or in-review → in-progress, on route `initiative:<slug>` naming the initiative, with the phase runner's branch | `RecordPhaseWork` (and `LinkPhase` for a kept runner the request does not list) | live project; gate passed, not closed; the ticket not another initiative's, not a scope request, not merged, released or rejected, listing no work runner that is not a phase runner, not in-progress or in-review unless it lists a phase runner, no `starting` claim but the run's own (`checkPhaseRequest`); an existing request is claimed (`starting`) by `StartPhase` until `RecordPhaseWork` records the runner or `UndoPhaseStart` takes the claim back after a failed spawn | `initiative run` |
| Request (epic) | ready → in-progress | `RecordPhaseWork` | the first phase runner recorded | `initiative run` |
| Initiative | approved → closed; its epic (ready, in-progress) and its ready scope requests no longer waiting → merged | `CloseInitiative` | live; gate passed; not closed; every phase of the approved pack has a done latest runner, a review runner of it when the phase takes one, and a merged or released request; no phase request the approved pack no longer holds is unfinished (`droppedPhases`: neither merged, released, backlog nor rejected, or with a live runner); no phase card, as HEAD or the base commits it, still holds the card template's changelog line (`phaseCardsUnfilled`); the epic has a card on HEAD or the base, in the checkout, or as its request runner's draft, which close commits (`epicCard`); checkout not busy, base branch known, not on it and not detached | `initiative close`, after cleanup's merged check (`Cleanable`) moves merged phase requests |
| Project changes | restored | `undoGraduate`, which restores each change still as `graduate` wrote it and keeps one another command changed since | none | `graduate` when it fails |

`milestone start`, `chain`, `done`, `reopen` and `close`, and `initiative run` and `initiative close`, hold the project's `milestone` lock for their whole run. `approve`, `cr decide`, `backlog add`, `dep`, `decide`, `project run`, `project request`, the other `project initiative` subcommands and `graduate` do not take it.

### Chain

`PlanChain` maps each plan node to the newest task of stage `<M>/<node>`, and compares the `node` that task recorded with the plan. A done or running node keeps its runner, unless the plan changed its title or type: then chain is refused (stop a live runner and chain again; give a done node a new id). A change of `paths` never refuses: it is ignored for a done node, and for a running node the runner is kept and a note says the new paths apply only to a new run. A waiting runner is kept only while it matches its node (paths included), waits for exactly the runners of its node's parents and has the node's branch; otherwise it is stopped and replaced (`ChainStep.Replace`). A failed or stopped node is spawned again, on `<branch>-r<k>` when its branch is taken (`PickBranch`), based on its old branch only while its parents are done. The branches of kept and live nodes are reserved, so no two nodes share one. The close runner is queued after the final integrate runner with no explicit base (`CloseStep`); like a feature child with a single parent, it takes its parent's branch when it starts. A close runner that `milestone close` spawned outside the chain (it waited for no runner) that is done or live makes chain refuse: its release would lack the chain's features.

### Phases

`PlanPhases` lays out an initiative's phases with the same step layout as `PlanChain` (`layoutSteps`, `keepStep`, `PickBranch`, `checkBranches`), from the pack version the user approved. A phase has any number of dependencies, each phase is cut from the base branch (`branch.base`, else origin's HEAD), and there is no final integrate node, no close runner and no `release/M<n>` branch. A phase depends on its dependencies' runners being done, not merged: it starts as soon as they are done, from the base branch, so it does not hold their work until the user merges it into the base. A phase is found by its ticket; its title and `migration` are compared with the `node` its latest runner recorded (`phaseChange`): a change refuses a done phase (give the changed work a phase with a ticket and a branch of its own) and a running one (stop it, then run again), and replaces a waiting one; a change of paths is handled as for a milestone node. A done or running phase keeps its runner; a waiting one is kept while it waits for exactly the newest runners of its dependencies on its branch with its paths, else it is stopped and replaced; a failed or stopped one runs again, on `<branch>-r<k>` when its runner created the branch, cut from the base branch again, never from its earlier branch: cleanup's merged check compares a work runner's branch with the base it was cut from, so a phase cut from its earlier branch would count as merged without reaching the base. A phase runner records its `node` (type `phase`) when it is spawned, as `--stage` is recorded, so a run that stops half way still finds it. An unfinished runner carrying a phase's ticket that is not the phase's own, as one spawned by hand, is refused before anything is spawned, and so is a run while a phase request the approved pack no longer holds is unfinished (`droppedPhases`). A kept phase that takes a review and whose runner has none, as when its queue failed, gets its review queued and recorded (`ReviewMissing`, `RecordPhaseReview`).

## Shared files and locks

A file that two processes can rewrite is rewritten under one rule:

1. A read-modify-write holds a lock on something that is never renamed or removed while it is held. It reads the file inside the lock, writes it with `fsutil.WriteFileAtomic` (a temporary file renamed over it, keeping the mode and writing through a symlink to its target), and releases the lock. `fsutil.Update` does all of this.
2. The lock lives with the owner of the file:
   - a kit state file has a sidecar `*.lock` in the state folder (`task.lock`, `seq.lock`, `projects.lock`, `main-sessions.lock`, `main-projects-<hash>.lock` and the others);
   - a file in a folder another program owns (`~/.claude.json` or `$CLAUDE_CONFIG_DIR/.claude.json`, `<claude config>/settings.json`, `<codex home>/config.toml`) is locked by a flock on that folder, so no lock file is left in the user's folders;
   - a repository file the kit rewrites uses the store lock that already guards it: the plan lock for `plan.md` and phase files, the project's `checkout` lock for handbook renders.
3. When a program outside the kit also writes the file (Claude Code, Codex), `fsutil.Update` reads it again after the write, inside the lock, and checks that the change landed. If not, it runs the whole attempt again, at most 3 times, and then returns an error that names the file. The locks are advisory, so they order the kit against itself; against Claude Code and Codex the check is the only guard.
4. Create-if-absent (`config.yaml`, the Telegram `access.json`) uses `fsutil.CreateExclusive`: a finished temporary file is linked to the target, which fails when the target exists. Never stat, then write.
5. Lock order: for a project, `milestone`, then `checkout`, then `record`; for a plan, the plan lock, then a task's `phase-check.lock`. `branch-base.lock` comes after those: spawn holds it from reading a task's parents until the task is written, and cleanup from reading the waiting tasks until it records a branch deleted, so a task never starts from a branch cleanup deleted after it chose it. A task's `task.lock` is never held while another lock is taken, and a folder lock is never nested. A project's lock files live in `<S>/project-locks/<name>/`, outside the project's folder, and are never removed; `ForgetProject` takes the three project locks in that order before it removes the project's folder.

`acceptPhase` writes a phase file's `status:` without the plan lock. `plan run` holds that lock while a spawn settles a done parent through `acceptPhase`, and `planDone` holds it while it calls `acceptPhase`; a flock is not reentrant, so taking it there would hang. The kit only writes `completed` to a phase file, and the write is atomic, so a reader never sees a cut file and two kit writers agree.

## Invariants

A rule marked *liveness* holds only once the follow-ups are done: it skips a task whose parent finished within the settle window or is in `InFlight` (see [The checker](#the-checker)). A rule marked *needs git* reads the repository, so `CheckInvariants` does not check it.

### Task rules

#### waiting-task-has-a-path

*Liveness.* A queued task has at least one parent that is not terminal. A queued or held task has no parent that failed, stopped or does not exist. No task is queued without a parent.

#### worktree-recorded

A task with `useWorktree` has a `worktree` with a branch from its first write.

#### stopped-gets-no-agent

A task stopped before its pane is recorded never gets a tab, an agent or a prompt. In a snapshot: a stopped task with a pane has its runner closed, or a close in progress.

#### terminal-stays-terminal

A terminal task leaves its status only through `send` reopening a done or failed task. A reopened task is running, or past running needs a human or starts a fallback; it never waits again. Checked against `Prev`.

#### fields-match-status

`finishedAt` is set exactly when the task is terminal. A live task holds `pendingDone` only while running and `question` only while it needs a human; a terminal task keeps the last of each.

#### links-resolve

Every id in `after`, `checkoutOf`, `fixupOf` and `review.of` names an existing task. `after` names neither the task itself nor a task that waits for it.

#### one-live-runner-per-step

At most one task is live per project stage, per plan phase, and per plan's final review.

#### plan-run-finishes

*Liveness.* Once every task of a plan run is terminal and the newest task of every phase is done, plan-done was emitted for that set: the plan's marker holds those phase tasks and the newest final review and fixup.

### Chain and milestone rules

#### child-follows-current-parents

After `chain` returns without error, the `after` of each queued chain task names the newest runners of its node's parents in the plan at HEAD, plus the main-checkout ids `spawnStage` adds. Without git the checker checks the part it can see: a queued chain task waits for no runner that a newer runner of the same step replaced.

#### base-is-a-parent-branch

When a waiting chain task's explicit `worktree.base` is the branch of another task of its project, it waits for that task, and that task is the newest runner of its stage.

#### base-branch-exists

*Needs git.* The base branch of a waiting task, or the branch of its single parent when its base is empty, exists until the task starts.

#### done-milestone-frozen

A done milestone's title, planned date, features, tag, closed date and branch change only through `milestone reopen`. A feature that `healMoved` drops because a later milestone that is not done lists it counts as moved, not changed. Checked against `Prev`.

#### milestone-order

Each milestone status is planned, in-progress or done. At most one milestone is in progress. Every milestone before one in progress or done is done.

#### feature-in-one-milestone

Each feature id appears in at most one milestone.

#### rollback-undoes-only-itself

A failed command's rollback reverts only the fields that command set. A single snapshot cannot show this; tests check it on the command that rolls back.

#### done-milestone-has-release

A done milestone has a tag, a closed date, released notes and a done close runner. That the tag exists *needs git*.

#### done-milestone-has-no-live-runner

No task of a done milestone's steps is live.

#### chain-matches-plan

*Needs git.* Every live chain task's stage names a node of the milestone plan at HEAD, or the kit's close or final integrate step.

### Project rules

#### live-has-no-discovery-runner

No task of a live project at a stage `project run` refuses on it (the discovery stages `intake`, `spec`, `ux`, `design`, `architecture`, `roadmap` and `pack`, and `change`, `graduate`, `adopt-audit`, `adopt-docs` and `adopt-baseline`) is live or waiting. `adopt finish` checks it before the project goes live, and `project run` keeps it after, by refusing those stages on a live project. Neither takes a lock the other holds, so a stage run racing a finish can still start; the checker reports it.

A live project also runs no spec or pack gate outcome, milestone command, change request decision or graduation: each refuses before it changes anything. The `request` and `delta-pack` stages are the reverse: only `project request` and `project initiative pack` start them, and only on a live project. Its initiatives' gates are decided by `project initiative approve|changes|reject`, refused on a project that is not live.

#### initiative-phase-runs-once

At most one runner of each phase of an initiative is live (a task carrying the phase's ticket that recorded a `phase` node; review runners aside). Once the initiative is closed, none is, and each of its phase requests is `merged` or `released`, or, for a phase a later pack dropped, `backlog` or `rejected` (`PhaseRequestFinished`). `initiative run` keeps the first part by keeping a phase's live runner and refusing any other live one with its ticket, under the project's `milestone` lock; `initiative close` establishes the second, refusing while a phase the approved pack dropped is unfinished, and `run`, `pack`, gate outcomes and every request naming the initiative, by `--initiative` or by its route, refuse a closed initiative.

### Cleanup rules

#### cleanup-spares-live-work

Cleanup never removes a worktree or deletes a branch that a live task runs in, shares through `checkoutOf`, or will start from. The checker sees the recorded part: a removed worktree a live task shares, and a deleted branch a waiting task starts from.

#### live-task-has-checkout

The worktree of a live task was not removed.

#### merged-tip-has-ref

*Needs git.* Every recorded merged tip has its `refs/hrk/merged/` ref.

### News rules

#### cursor-within-log

Every cursor offset is at most the size of `events.jsonl` and falls on a line boundary. It reads files, so `CheckInvariants` does not check it.

### Accepted behaviour

These are not rules:

- A crash between the `cleanable` event and the `offered` write repeats the `cleanable` notice once.
- A Stop hook's wake does not move the cursor: the hook keeps a standing offer mark past the news, and the `hrk wait --all-news` fetch the wake asks for prints the lines and only then saves the cursor. A later hook that does not find the wake's `(offer N)` token in the transcript clears the mark and offers the news again (see [setup.md](setup.md#the-auto-re-arm-hook)).
- Cleanup may offer a close runner's release branch once it is merged, before `milestone done`; `done` finds the merge without the branch.

## The checker

`internal/runner/invariants.go` holds the checker:

```go
func (r *Runner) Snapshot() (Snapshot, error)
func CheckInvariants(s Snapshot) []Violation
```

- `Snapshot` reads every task, the record of every registered project, and every plan-done marker, and sets `Now`. The caller sets `Settle`, `InFlight` and `Prev`.
- `CheckInvariants` reads nothing but the snapshot: no git, no herdr, no files. It is cheap enough to run after every step of a test.
- `Settle` is the settle window. Tests use 0 once they have run every follow-up; checks of a live store use a window longer than a follow-up's normal run.
- `InFlight` names the parents whose follow-up has not run yet, for tests that hold follow-ups back.
- `Prev` is an earlier snapshot of the same store. Only `terminal-stays-terminal` and `done-milestone-frozen` read it, and they are skipped without it.
- The rules are a table in `invariants.go`, one function per rule, each with a comment that states it. Violations come sorted by rule, project and task.
- `SettleWaiting` runs `waiting-task-has-a-path` and `plan-run-finishes` on the tasks and plan markers alone, and repairs what they find through `Settle` and `planDone`. Nothing else repairs.
- `internal/runner/sequence_test.go` drives a store through random steps (spawn, launch, report, a gone agent, a passed launch deadline, a run or lost follow-up, stop, a stop during a launch, release, answer, send and the sweep) and checks every rule after each step. Its count follows `-quickchecks`, and `-seqseed` replays a failure; a failure prints the minimal steps.
