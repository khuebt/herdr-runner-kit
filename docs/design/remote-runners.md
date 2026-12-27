# Remote runners: design

**Status: design. Not shipped.** Each section names the release that ships it once it has. Until then nothing on this page works.

| File | What is in it |
|---|---|
| This page | The decisions, state, processes, protocol, tasks, invariants, delivery, and what is still open |
| [Security](remote-runners-security.md) | Sections 9 and 10: ssh, what leaves the main, what comes back, the hold, the git access modes, and [what the kit cannot do](remote-runners-security.md#109-what-the-kit-cannot-do) |
| [Background](remote-runners-background.md) | Sections 3 to 5 and the appendices: what herdr provides, where the kit assumes one machine, the architectures compared, what was tested |
| [Behaviour matrix](remote-runners-matrix.md) | Every behaviour, its invariant, and the test that proves it |

Section numbers run across the first three files.

Source read: `main` at 036914e (0.29.0), herdr 0.9.5, on 2026-12-27.

## 1. Summary

`hrk spawn --machine <name>` starts a runner on another machine. Its news, output files and branch reach the main session the way a local runner's do: through the main's own `events.jsonl`, once, in order, whatever breaks in between. An unreachable machine is one news line after 5 minutes and never a failed task.

**The shape.** hrk and herdr are installed on the other machine, and each machine keeps its own state. The remote hrk runs the runner as it does today. The main keeps a small task record, called a **stub**, and pulls the remote event log over ssh. Each pulled event is appended to the main's own log, so the cursor, the lease, both Claude hooks, `hrk wait` and the pi and omp bridge keep reading one local log.

Three facts decide this:

1. **An unmodified hrk already works on the far side.** Driven over plain ssh, hrk 0.29.0 spawned, committed, reported, asked, was answered and handed back its branch. With the network cut during a run, the runner finished and reported anyway, and reading its log from a saved offset afterwards gave every event [T].
2. **A callback from the runner to the main is the fragile direction.** Over a reverse tunnel during the same cut the caller timed out, yet its message arrived after the network came back [T]. A caller that retries on timeout would report twice, and one that gives up would report a failure that did not happen.
3. **herdr is a good remote control but not a news channel.** `herdr --machine` works for panes, tabs and agents, but it does not retry, does not replay events, and hung for at least 25 seconds during a network cut [T].

### 1.1 What works where

| Remote OS | Verdict |
|---|---|
| Linux (x86_64, arm64) | First. x86_64 was tested in containers with a stand-in agent, not with a real one. |
| macOS | Second. hrk builds for it; nothing was run on it. Login over ssh and sleep are the open risks. |
| Windows with WSL2 | As Linux, when WSL2 has its own reachable ssh server. Not tested. |
| Windows without WSL | Does not work. herdr runs there according to its docs, but hrk does not compile for Windows. |

### 1.2 Terms

- **Main** or **main machine**: where the main session runs. **Remote**: the machine where the runner runs. Examples call it `box`.
- **Stub**: the main's task record for a remote runner. It has a normal local id such as `t57`; the remote task behind it has its own, such as `t4`.
- **Link**: the record on the main that ties a stub to its remote task. **Origin**: the record on the remote that ties a task to the main that asked for it. The **origin key** names the pair.
- **Feed**: a command on the remote, run over ssh, that prints log entries from an offset.
- **Puller**: the process on the main that starts the feed and applies what it prints.
- **Tip**: the newest commit of a branch that was fetched from a machine.
- **Quarantine repository**: the repository on the main, apart from the user's, that a result is fetched into. Its commits stay there until a person **releases** them ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)).

### 1.3 How claims are marked

- **[C]** read in the source at 036914e. File and line numbers are those of that commit.
- **[T]** tested; [appendix A](remote-runners-background.md#appendix-a-what-was-run) lists what was run.
- **[R]** checked against official documentation on 2026-12-27.
- **[D]** stated by the herdr, Claude Code or Codex docs, not tested.
- **[U]** unverified. [Section 16](#16-open-at-design-time) lists each one with the step that settles it.

## 2. Decisions

These are settled. They change only by a new decision, not by a review comment.

| Decision | Where it lands |
|---|---|
| Any operating system in the end: Linux first, macOS second, Windows through WSL2 as Linux, native Windows last and separate. Native Windows is decided after its own report; the default is not to port. | [13](#13-operating-systems), [14.1](#141-phases) |
| State stays per machine. The main keeps a stub and pulls the remote log over ssh. | [5](remote-runners-background.md#5-the-architecture-and-what-it-was-chosen-over), [6](#6-state) |
| An unreachable machine is one news line after 5 minutes. The task is not failed. | [8.8](#88-outages) |
| Telegram stays simple: messages go through the main's normal news. The remote sends nothing for such a task. | [7.1](#71-the-puller-on-the-main), [7.5](#75-applying-one-event) |
| The agent account is set per machine; a separate account is advised, and the test machine of the gates has one. The user logs in on the machine. | [9.2](remote-runners-security.md#92-agent-credentials-on-the-remote) |
| Git access is set per machine: `none` (default), `branch` or `full`. The main alone decides merges. The kit never reads or copies a key. | [10](remote-runners-security.md#10-git-access-modes) |
| `branch` and `full` publish to a fork owned by the machine's account. Publishing to the real repository (`--same-repo`) is built only on request. | [10.2](remote-runners-security.md#102-the-publish-target) |
| `branch` and `full` ship for GitHub targets only. A machine may hold several forks, each with its own deploy key behind a host alias. | [10.3](remote-runners-security.md#103-the-key-on-the-machine-is-a-deploy-key-of-the-target) |
| In `full` the main opens the pull request, so no `gh` login lives on the remote. | [10.6](remote-runners-security.md#106-the-pull-request) |
| `spawn --pr` is refused when a workflow of the real repository names a runner that is not GitHub's own, and when the workflow files cannot be read. | [10.7](remote-runners-security.md#107-when-the-kit-opens-no-pull-request) |
| A result that changes files under `.github/` is published as usual, and the kit opens no pull request for it. | [10.7](remote-runners-security.md#107-when-the-kit-opens-no-pull-request) |
| A code spawn whose base holds commits that are not on the real repository is refused. The consent to publish them is asked once, at a terminal, by `machine repo --url`, and stored per target. `spawn` has no flag for it. | [10.4](remote-runners-security.md#104-commits-that-are-not-pushed-yet) |
| Nine actions need a terminal. One of them is the release of a result fetched from a machine, so Telegram cannot release it. A Telegram reply still releases a held task, as today. | [9.3](remote-runners-security.md#93-what-leaves-the-main), [9.5](remote-runners-security.md#95-code-from-a-machine-is-held) |
| Commits fetched from a machine stay in the quarantine repository until `hrk release <stub>` at a terminal. No test of ancestry decides anything. The price, accepted: in mode `none` a result can no longer be merged after only a yes on Telegram. | [9.5](remote-runners-security.md#95-code-from-a-machine-is-held), [8.4](#84-transfers) |
| A local `spawn --after <stub>` is refused for good. When the stub is done, the main spawns the next task itself. | [8.2](#82-what-spawn---machine-refuses), [9.5](remote-runners-security.md#95-code-from-a-machine-is-held) |
| The remote takes no late report. A `send` or `answer` that ends unknown stays unknown, and the user recovers with `peek`, `keep` and `send`. | [8.6](#86-send-and-answer-against-the-feed) |
| `hrk sync` refuses unreleased code from a machine, with no way to confirm it through. | [9.5](remote-runners-security.md#95-code-from-a-machine-is-held) |
| `sync` and `usage` on a stub are not built. `--machine` together with `--after` is refused. | [8.2](#82-what-spawn---machine-refuses), [8.5](#85-commands-on-a-stub) |
| One soak week with real research tasks comes before code tasks. | [14.2](#142-gates) |
| The first gate is a real Claude runner, with an account of its own, on a real Linux machine, by hand: a virtual machine on the owner's Windows laptop. | [14.3](#143-the-real-agent-gate) |

## 6. State

```text
main machine                                      remote
------------                                      ------
hrk spawn --machine box
  1 check versions, herdr, agent      --ssh-->    hrk __remote check
  2 push the base commit              --ssh-->    refs/hrk/base/<nonce>
  3 write the stub t57 and its link
  4 start the runner                  --ssh-->    hrk __remote spawn --origin <key>
                                                    -> normal local task t4
                                                       watched by hrk __watch

hrk __pull box (one per machine)      --ssh-->    hrk __remote feed --from <offset>
  fetch the branch into quarantine,                 reads the remote events.jsonl
    copy outputs                      <--lines--
  update the stub t57
  append the local event

hrk release t57 (a person, at a terminal)
  import the commit into the user's repository

send, answer, peek, keep, stop        --ssh-->    hrk __remote ctl, on t4
```

### 6.1 New pieces

Phases 3 to 7.

1. **Machine list**, `machines.json` in the state folder. It is not in `config.yaml`: that file is parsed strictly (`KnownFields(true)` in `internal/config/config.go`) [C], so a new key there would stop every older hrk from starting.
2. **`internal/remote`** runs ssh with fixed options and a deadline, builds every git and `gh` call of this feature, parses feed lines and reads files.
3. **`hrk __remote <verb>`**, hidden, on the far side ([7.4](#74-the-wire-protocol)).
4. **`hrk __pull <machine>`**, hidden and detached, on the main ([7.1](#71-the-puller-on-the-main)).
5. **`hrk __watch`**, hidden and detached, on the remote ([7.2](#72-the-watcher-on-the-remote)).
6. **`--machine`** on `spawn`, a branch for stubs in the control commands, and the `hrk machine` commands.

`internal/remote` and the test package `internal/remotetest` each need a row in `internal/archtest/arch_test.go` and in `docs/architecture.md`. The watcher lives in `internal/wait`, because `internal/wait` already imports `internal/runner` (`internal/wait/delivery.go:21`) [C] and the reverse would be a cycle.

### 6.2 The machine commands

| Command | What it does | Phase |
|---|---|---|
| `machine add <name> --ssh <target>` | Resolves the route, shows it, asks for a typed confirmation, runs one check through the candidate hrk paths, and writes the record only after a good one, with the absolute hrk path that the answer names | 3 |
| `machine list`, `machine check <name>` | The machines; one line per item of the check answer. `check` exits 1 when a spawn would be refused. A value that cannot be read is "unknown", never good | 3 |
| `machine remove <name>` | Refused while a link needs the puller, with the stubs and what each still needs. Otherwise a tombstone stays, and the output lists what remains on both machines with the commands that remove it: repositories, `origins.json`, worktrees, `refs/hrk/remote/*`, copied outputs, and the results that nobody released, which can still be released | 3, 6 |
| `machine remove --force` | For a machine that is gone: fails its stubs, says that unfetched work is lost, prints the revoke list | 7 |
| `machine off`, `machine on` | The switch for all machines ([12.2](#122-switches)) | 3 |
| `machine adopt` | After the state folder was copied to another host: "this is the same main, moved" or "new main" | 3 |
| `machine repo <name> --allow` | Run in a repository: allows it for that machine | 7 |
| `machine repo <name> --url <fork>` | Records the publish target of the repository for that machine | 10 |
| `machine prepare <name>` | Pushes the default branch with no time limit; can be interrupted and repeated | 7 |
| `machine quarantine <name>`, `--off` | Off for one machine; lifting it needs a terminal | 7 |
| `machine check <name> --audit` | Proves that no event was lost, doubled or reordered ([8.9](#89-audit)) | 8 |
| `machine stop-leftover <name> [--main <id>]` | Stops live tasks on the machine that have an origin but no link here | 8 |
| `machine set <name> --git none\|branch\|full` | Changes the git mode | 10 |
| `machine upgrade <name>` | Upgrades hrk on the machine ([8.10](#810-upgrading-a-machine)) | 11 |

Names, targets and paths are checked against a fixed character set. A target may not start with `-`. The name `off` is reserved, because the switch file and a machine's folder share one parent.

### 6.3 Links and origins

Phases 4 (origins) and 6 (links).

An hrk that rewrites a task drops fields it does not know (`internal/state/store.go:109,129,252`) [C], and `hrk stop` and `hrk keep` do write a stub [C]. So the link lives in a file of its own, and the stub keeps only `machine`, a display hint.

**On the main, `machines/<name>.links.json`.** Per stub:

- the origin key, the state, the spawner's pid and start time, the remote id, the last applied position, and the status the puller last wrote to the stub, which shows when something else changed it;
- the result branch, its base, the tip that was fetched last and the one that was released last ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held));
- the Telegram context;
- the pending requests, each with its id and the sender's pid and start time;
- from phase 10: the publish state, the pull request's number, the `gh` context, and the checks that are owed.

Per machine:

- the feed position and the outage timer;
- what the puller left out on purpose: offset ranges, each with its reason. They are kept per machine because a bad line belongs to no stub, and they are capped; past the cap the oldest are merged into one span that the audit names as not comparable.

A tombstone keeps the base and the tips of a removed machine's stubs, and the quarantine repository stays, so such a result can still be read and released.

**On the remote, `origins.json`.** The origin key to `reserved`, a remote task id or a refusal; the request hash; the requests seen with their state; the main id. The origin key is also stored in the remote task, so the table can be rebuilt after a power loss.

**Rules for both files:**

- **Format version.** A binary that meets a newer version does not write the file and says "upgrade hrk". `hrk upgrade` refuses a version without this feature while a link needs the puller.
- **Origin key:** `<main id>:<stub id>:<nonce>`, the nonce random per spawn. A known key returns its task only when the request hash matches; otherwise it is refused. A restored or copied state folder therefore never attaches a new prompt to an old runner.
- **Main id.** Random, created once, stored with a hash of the host's machine id. On a mismatch every remote command is refused until `hrk machine adopt` chooses. Two mains can share one remote.
- **Lock order.** On the remote: origins before events, never the reverse, both with a timeout. `spawn` holds the origins lock only to write `reserved`, releases it, creates the task, then records the id. `feed` never holds both.
- **No `schemaVersion` bump.** A newer schema on disk makes every older binary refuse the state folder (`internal/state/migrate.go:44,197`) [C].

**Link states:** `preparing`, `sent`, `unanswered`, `linked`, `settled`, forward only. There is one way back, `settled` to `linked`, and only through a request id that the main recorded in the link before the ssh call of a `send` or `answer`: by the event that carries it or, when the remote log was replaced, by a status reading that carries it ([8.6](#86-send-and-answer-against-the-feed)). Every write is a guarded transition. A link can carry one mark, `waiting`: a reviewer whose remote task is still queued behind its writer ([8.7](#87-reviews-run-on-the-remote)).

### 6.4 The shape of a stub, and the guards it needs

Phases 6 (readers), 7 (control), 9 (cleanup, the release).

A stub is: status `starting`, `running`, `needs-human`, or terminal; `Herdr.PaneID` empty; `Worktree == nil`; `UseWorktree` false; `LauncherPID` 0; `LaunchDeadline` zero; `Plan`, `Project`, `CheckoutOf` empty. `isStub` reads the link table, and a removed machine leaves a tombstone, so old stubs stay stubs.

| Place | Today [C] | Needed |
|---|---|---|
| `control.go` `Stop` | Marks stopped, fails dependents, closes nothing | Send stop to the remote, or queue it ([8.5](#85-commands-on-a-stub)) |
| `control.go` `Keep`, `Send`, `Answer`, `Peek`, `Focus` | `liveTask` refuses; `Keep` writes | Pass through, or refuse by name |
| `cli/report.go`, `report.go` `Report` (`internal/runner/report.go:69-75,123-131`) | `hrk report <status> --task <id>` needs no pane and ends any started task, then starts its children | `isStub` is tested first: every report on a stub is refused before anything is written. Only the puller moves a stub |
| `report.go` `settle` | A queued child starts when its parents are done, with their text in its prompt | A stub has no children. One that an older hrk queued behind a stub fails with a line that says to spawn it again ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)) |
| `planrun.go` `planDone` | `acceptPhase` on the local checkout | Never reached: `Plan` is refused on a stub |
| `cleanup.go` `startsFrom`, `Cleanable` | Act on `Worktree{Path:""}`; skip `Worktree == nil` | Stub branches come from the link table |
| `invariants.go` (doctor) | `worktree-recorded`, `base-branch-exists` | Stub rows and link checks |
| `cli/project.go:760`, `project/close.go:112`, `initiative_run.go:1104` | Count only tasks whose `Project` is the named project | None. `Project` is empty on a stub, so all three skip it already |
| `control.go` `LeftFiles` (`:384-399`) | A task without a worktree "worked in the local checkout" | Skipped for a stub |
| `state/migrate.go` `LiveTasks`, `cli/upgrade.go:211-218` | A running stub counts as a live local runner | A stub does not block a migration; an unsettled link blocks only a downgrade |
| `cleanup.go` `verdict`, `recordMergedTips`, `deleteMergedBranch` | Dereference `Worktree` | Take a branch, a root and tips; a stub's merged tips are stored in its link |
| `backstop.go` `CheckLaunch` | Never fires without PID and deadline | A stub in `starting` for 10 minutes with the link up is one news line |
| `spawn.go` `Spawn` with `--after` | A child of any parent is accepted | A stub is refused as a parent, for good: the parent's text would enter a local prompt unfenced, and a task would start by itself on a result nobody read. A remote child (`--machine` with `--after` or `--checkout-of`) is refused too: it would have to start from the settle path, which must not wait for the network (I18) |
| `cli/wait.go` `release`, `route.go` `RouteTelegram` (`internal/cli/wait.go:182-199`, `internal/runner/route.go:85-120`) | `hrk release` opens a held task; a reply tagged with a finished task is answered "nothing to answer" | For a stub `hrk release` releases its result, at a terminal only. The answer to a tagged reply names that command while the result is not released. A held task is released as today ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)) |
| `sync.go` `Sync` (`internal/runner/sync.go:60-115`) | Merges any ref into the worktree of a running local task; refuses one that git cannot resolve (`:86-89`) | None. An unreleased commit is not in the user's repository, so it is refused already ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)) |

### 6.5 Where things are stored

| Machine | Path under the state folder | Content |
|---|---|---|
| Main | `main-id` | Random id and the host binding |
| Main | `machines.json` | Name, uid, ssh target and pinned route, hrk path, repositories folder, git mode, prefix, account label, agent config folders, herdr profile id, allowed repositories, their publish targets and the GitHub account of the main recorded with each target, quarantine |
| Main | `machines/off` | The off switch |
| Main | `machines/<name>.lock` | The puller's lock |
| Main | `machines/<name>.links.json` | Format version, links, position, outage timer, tombstones |
| Main | `machines/<name>/quarantine/<repository hash>.git` | Where a result is fetched, as `refs/hrk/result/<stub>`, and stays until its release; borrows the user's objects as an alternate |
| Main | `tasks/<stub>/out/` | Copied output files |
| Remote | `origins.json` | Format version, origin keys, refusals, requests |
| Remote | `events.id` | The log id |
| Remote | `<repositories folder>/<main id>/<name>-<hash>` | The kit's repository, mode 0700, outside the state folder. The hash covers the main id and the repository's path on the main, so the folder name, from which herdr builds its worktree path, differs between two mains with a repository of the same name |
| Main repository | `refs/hrk/remote/<machine>/<stub>` | The result, once it was released |
| Main repository | `refs/hrk/base/<machine>/<stub>` | The base of a code task, from its spawn to its cleanup. The quarantine repository borrows these commits, so `git gc` must not remove them |
| Remote repository | `refs/hrk/base/<nonce>` | Pushed base |

New JSON fields, all optional:

| Record | Field | Meaning |
|---|---|---|
| Task (stub) | `machine` | Display hint only |
| Task (on the remote) | `origin` | The origin key |
| Task (on the remote) | request id | The last `send` or `answer` that took effect, stored by the same write that follows the typing |
| Event (on the main) | `origin` | Machine uid, log id, kind (`event` or `status`), end offset, and the remote time for display |
| Event (on the remote) | request id | On a `sent` or `answered` event written through `ctl` |

## 7. Processes and protocol

### 7.1 The puller on the main

Phase 6.

`hrk __pull <machine>` is a hidden command, started detached. One instance runs per machine and state folder, held by `flock` on `machines/<name>.lock`.

It cannot live in `backstop.scan`, because that code does not run all the time [C]: a `wait` loop that finds news returns before `b.scan` (`internal/wait/wait.go:361-380`); the idle return also comes before it (`wait.go:397-421`); the Stop hook exits after it offers news or with `no-news` (`internal/cli/main_session.go:1300-1341`) and is replaced through `SIGUSR2`; its limit is 8 hours (`internal/install/hooks.go:42`).

**One definition of work.** `needsPuller(link)` is true when any of these holds:

- the link is not `settled`, also when the stub itself is terminal, because an older binary stopped or ended it on the main ([8.5](#85-commands-on-a-stub));
- a reviewer that is `done` has no verdict here yet ([8.7](#87-reviews-run-on-the-remote));
- an event is half applied;
- a result or an output is not fetched yet;
- a publish is pending;
- a request is pending: stop, cleanup, an acknowledgement of outputs, an unresolved spawn, or a send or answer whose id is still in the link ([8.6](#86-send-and-answer-against-the-feed)).

A result that waits for its release is not on this list: it is on the main.

It decides puller start, puller exit, `machine remove` and `doctor`. A narrower test, `expectsNews(link)`, leaves out the work that is not expected to produce a line for the user: a pending cleanup, a pending acknowledgement, and a verdict that follows its `done`. Only `expectsNews` feeds the idle rule.

**Start.**

- Starters launch the process without testing the lock. The child waits up to 2 s for the lock and exits quietly when another holds it.
- Starters are `spawn --machine`, the first action of `wait.Run` and of the Stop hook (before their idle check), `list`, `machine check` and `hrk main`. Each reads the links first and starts a puller only for a machine that has a link in need of one. With no such link a starter costs one read of the link files and no process.
- The 2 s scan loop of `wait` and of the Stop hook starts it again, at most once a minute, when a link needs it. One `wait` run lasts up to 30 minutes (`internal/wait/wait.go:30`) [C], and without this a puller that died just after the run began would stay dead that long.
- A process that is itself a runner (`HRK_TASK` set) never starts one.

**Exit.** After 60 s without work the puller releases the lock, reads the links again, and takes the lock back when work appeared.

**Upgrade.** Before each applied event and at each heartbeat the puller compares the binary on disk with its own and re-executes the new one.

**Environment.** Built, not inherited: no `HRK_TASK`, no `HRK_ATTEMPT`, no caller's `CLAUDE_CONFIG_DIR`. The Telegram context of a stub (the spawner's `CLAUDE_CONFIG_DIR`, `TELEGRAM_STATE_DIR` and `HRK_TELEGRAM`; the code reads all three, `internal/telegram/creds.go:82-92` [C]) is stored in its link at spawn and used when its events are recorded. `gh` gets an environment of its own ([10.8](remote-runners-security.md#108-which-login-gh-uses-on-the-main)).

**Authentication.** A failed ssh authentication is its own error and its own news line. After 3 in a row the puller exits, so that the next starter's environment (its `SSH_AUTH_SOCK`) is tried, and `spawn --machine` replaces a puller that is failing this way. The link file records that the line was written, until a connection succeeds, so a restarted puller does not write it again.

**Idle.** `idleLine` and the Stop hook's `no-news` exit treat a link that expects news as active. Without this, a puller killed between the stub update and the append leaves a finished stub, an idle main and no news. Three kinds of link do not count:

- links of a machine that is off or quarantined: nothing can arrive from it, so the main may report idle, and one line says that news of that machine is paused;
- links of stubs that belong to another owner, as only its own tasks count today (`internal/wait/wait.go:394-397`, `ownTasks`) [C]: a live stub of another main on the same state folder does not keep this one awake;
- links that wait only for housekeeping. They keep the puller and `machine remove`, not the main. Otherwise one cleanup that waits for a machine switched off over a weekend makes every `hrk wait` run its full 30 minutes.

`internal/wait` therefore changes in three places: the start call, its repeat in the scan loop, and the idle rule. The lease, the cursor and the prompt hook stay as they are. The main is woken by today's Stop hook: its wait watches the log, and a hook that sleeps until its next GC looks every 5 s whether the log grew (`internal/cli/main_session.go:1141-1144,1308`) [C]. Telegram goes out when the event is applied, also when no main session runs: `Runner.record` on the main hands it to the detached `hrk __notify`, so the puller never waits for Telegram (`internal/runner/notify.go:20-35,72-85`) [C].

### 7.2 The watcher on the remote

Phase 4.

The watchers act, they do not only report [C]: `WatchProgress` nudges and then interrupts a stalled agent, the usage-limit watcher switches the agent, `CheckLaunch` fails a dead launch, the lost-runner check fails a task whose agent is gone, and a stale held `done` is released. A prompt that blocks the agent is not answered by any watcher: it is `stalled` news at once, or, when it is one that the agent denies by itself after a time, only when it outlasts that time (`internal/runner/backstop.go:105-121`). None of this runs without a `wait` or a hook on that machine. With the main closed overnight a stalled runner would sit until morning, and its `stalled` event would not exist for the main to pull.

So `hrk __watch` runs on the remote, one instance per state folder, with the existing backstop for tasks that have an origin. `__remote spawn`, `feed` and `check` start it. It has the start, exit and upgrade rules of the puller. The feed is a plain log reader.

- **It closes finished runners.** Today `GC` does that, called from the `wait` loop and the Stop hook (`internal/wait/wait.go:423`, `internal/cli/main_session.go:1300-1319`) [C], and neither runs on the remote. So `__watch` runs `GC` for origin tasks and stays alive while `NextGC` reports one due; otherwise every finished task would keep an agent process open there.
- **It finishes a review that lost its follow-up.** The verdict is written by the follow-up of the reviewer's `done`, and nothing repeats that for a review outside a plan run [C]. So `__watch` repeats it for a `done` origin reviewer without a verdict (phase 11). Both may run at once; only one of them records the verdict ([8.7](#87-reviews-run-on-the-remote)).
- **It clears a task's watch marks** when that task's watch goroutines return. The backstop marks a task as watched once per `wait` run and never clears the mark (`internal/wait/wait.go:721-764`) [C], because every `wait` builds a new backstop; without the clearing a reopened task is never watched again. The clearing is an option that only `__watch` sets, so an ordinary `wait` keeps today's behaviour.
- **It sends no Telegram message.** A task with an origin never does so from the remote, also when Telegram is set there.

The list of mirrored event types lives in `internal/remote`, which both `internal/wait` and `internal/runner` may import.

### 7.3 Helpers on a systemd remote

Phases 3 (the checks), 4 (the units) and 7 (the refusals).

- **Lingering is required.** With the default `runnerMemoryMax: 25%` the launch moves the agent into a transient scope of the user manager (`internal/runner/memscope.go`) [C]. Without `loginctl enable-linger` the user manager stops about 10 s after the last session ends and takes its scopes with it [R]. `spawn --machine` refuses a systemd remote without it.
- **Helpers start as user units.** `KillUserProcesses=yes` (the upstream default; Debian, Ubuntu and Fedora ship `no`) kills what an ssh session leaves behind [R]. A launcher or watcher started with `Setsid` from the ssh command would die there. So on a systemd remote hrk starts `__launch` and `__watch` as transient user units (`systemd-run --user`), and elsewhere as today.
- **herdr runs as a user service.** `__remote check` reports lingering, the setting and how herdr was started. `spawn` refuses when herdr was started from a session and `KillUserProcesses` is `yes`.
- **The watcher's unit has `Restart=on-failure`,** so a crashed watcher comes back without the main.
- **What a unit must be told.** It does not inherit the caller's environment, and `systemd-run` returns its own process id. The launch passes `PATH`, `HRK_STATE_DIR` and the herdr variables by name, and records the unit's main process id, not that of `systemd-run`, where `CheckLaunch` reads it.
- **After a reboot** there is no runner left to watch. The lost runners are reported when the next feed or check starts the watcher, which is accepted.
- **Login shell.** The launch types POSIX `export` lines into the pane (`internal/runner/launch.go:442-443`) [C], so the remote user's login shell must be sh, bash or zsh. `__remote check` reports it and `spawn` refuses another one.
- Whether the user bus is reachable from a non-interactive ssh command is **[U]** and is step 3d of the [real-agent gate](#143-the-real-agent-gate).

### 7.4 The wire protocol

Phases 3 to 5, extended in 10 and 11.

A remote command line is `<absolute hrk path> __remote <verb> <flags>`, with flag values from a fixed character set. No shell syntax and no user text is ever on it, nor on the command line of `ssh`. Requests go as one JSON document on stdin. On the remote itself the text then reaches the agent as it does today, as an argument of the local `herdr agent prompt` (`internal/herdr/client.go:353-355`) [C], so other users of that machine can see it in the process list. Output files come back as a length-framed stream, not through `tar`.

The protocol starts at version 1. Each answer is JSON lines on stdout; errors are `{"error": {"code", "message"}}` with a non-zero exit. The protocol range (minimum and maximum) is also in `hrk version --json`, so an upgrade can be checked before it is installed. A phase that adds a verb, a `ctl` action or a request field raises the maximum. A request is decoded strictly: an unknown field or action is the error `unsupported`, never ignored, so an older remote cannot do half of a newer request, such as starting only the writer of a review request.

| Verb | Request | Answer |
|---|---|---|
| `check` | None. From phase 10, optionally a JSON list of target hosts on stdin | hrk version, protocol minimum and maximum, executable path, OS, herdr state and how it was started, agents and their login state, hooks, kinds, git and its identity, linger, `KillUserProcesses`, user bus, login shell, clock, free disk, kept worktrees, mode of the repositories folder, live origin tasks per main as counts, traces of a `gh` login (not read), and in `branch` and `full`, for each target, the greeting's kind and the real host name behind the target's host |
| `repo` | `--main <id> --name <name>` | Absolute repository path, created with `git init` when missing |
| `spawn` | `--origin <key>`, JSON with the request hash on stdin | Remote task id; the same id on a repeat with the same hash; `refused` otherwise. A request with a review carries two keys and answers two ids, the reviewer's task being queued behind the writer's. A later review of a writer is a spawn request of its own, with its own key and hash and the field that names the writer's key |
| `feed` | `--main <id> --from <n> --after <hash> --log <id>`, heartbeat lines on stdin | `log-replaced`, or event lines with origin key and end offset, and a keepalive every 10 s |
| `resolve` | Origin keys and request ids on stdin | For each: `applied` with its result, `refused` from now on, `in progress`, or `unknown` for good |
| `status` | `--main <id>` | Per origin key, also one whose task is still queued: status, summary, question, decisions, outputs, branch, tip, the worktree's git state (branch, HEAD, uncommitted and untracked counts), the request id stored in the task, and from phase 11 a reviewer's verdict |
| `outputs` | `--origin <key> --from <file>:<offset>` | Framed files of the task's `out/`, resumable per file; symbolic links are not followed |
| `ctl` | `--origin <key> --request <id>` with `send`, `answer`, `peek`, `stop`, `keep`, `cleanup`, `ack-outputs`, and from phase 10 `publish --tip`; JSON on stdin | The result, by the request states of [8.5](#85-commands-on-a-stub) |
| `audit` | `--main <id>` | Raw offset, type, task id and origin key of every event, without the feed's filter |
| `upgrade` (phase 11) | `--to <version>` | Both versions, or a refusal that names the protocol gap |

**A `check` with target hosts is sent only after a plain `check`** showed that the remote's protocol range knows the field. The plain form carries no field, so any remote with the verb answers it. A remote below that range is refused for `branch` and `full` with "upgrade hrk on box".

**The feed ends by itself.** After a network cut the main's side noticed in 12 s with a 3 s keepalive, but the remote process was still running after the reconnect [T]. So the main writes a heartbeat to the feed every 10 s, and the feed ends on stdin EOF, on a write error, or after 45 s without a heartbeat. The puller ends a feed after 30 s without a line and reconnects. The limits are injectable for tests.

### 7.5 Applying one event

Phase 6; the branch from phase 9.

The puller applies events one at a time, in remote log order:

1. **Find it in the local log** by its identity. If it is there, go to step 5.
2. **Fetch what belongs to it.** For `done` and `failed`: the branch (phase 9) and the output files, by the limits of [8.4](#84-transfers). For `needs-human`: the output files, because a question can name a file that the user must read before the answer. The same holds when the change comes from a `status` reading.
3. **Update the stub:** status, summary, question, decisions, and outputs under their paths on the main. Files of an earlier report stay on disk, as today; only the list is replaced.
4. **Append the local event** through `Runner.record`, with the origin fields. That decides `quiet` and sends Telegram, with the stub's stored context.
5. **Save the position** in the link file.

Nothing follows on the main: no local task waits for a stub ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)).

A crash between 3 and 4 repeats an update that changes nothing, then appends once. A crash between 4 and 5 finds the event in the log and skips it. The link still needs the puller in every one of these states, so the next starter brings it back. The loop has named stop points between the steps for the crash tests.

**Event identity** is `(machine uid, log id, kind, end offset, stub id)`. The machine uid is random per `machine add`. The log id is random, stored beside the remote log when it is created; a log without one gets it on first use. `kind` is `event` or `status`. An offset alone is not unique across log generations or status lines.

**Only a fixed list of event types is mirrored:** status changes, `started`, `prompted`, `done-pending`, `done`, `failed`, `stopped`, `needs-human`, `answered`, `sent`, `stalled`, `unstalled`, `usage-limit`, `api-error`, `turn-ended-unreported`, `agent-switched`, `handoff`, and from phase 11 `review-verdict`. Never `plan-done`, `cleanable`, `held` or `processes-left`. Another type is counted and shown by `machine check`.

### 7.6 Positions, replaced logs and lost events

Phases 5 (remote), 6 (main) and 8 (a replaced log).

- **Asking.** The feed is asked `--from <offset> --after <sha256 of the last line applied> --log <id>`. It answers `log-replaced` when the id differs or the bytes before the offset do not end in that line.
- **Mapping.** Every line carries the origin key. The puller maps by key, never by remote id. An event for a `sent` or `unanswered` link links it on the spot.
- **A replaced log.** The old position is dropped, every stub is settled from `status`, and only then is the new position saved. A terminal stub never goes back to running because of a status line; the two exceptions are a request of the main's own whose id the status carries ([8.6](#86-send-and-answer-against-the-feed)) and a stub that an older binary ended by hand ([8.5](#85-commands-on-a-stub)). A task the remote no longer has fails its stub with "box no longer has this task".
- **A lost remote event.** On the remote the task file is the authority and the log may lose a line: the status is written first and the event after (`internal/runner/report.go:123-205`) [C]. So the puller also calls `status` at each connect and every 5 minutes. When the feed is caught up and a stub differs from a terminal or `needs-human` status on two readings at least 10 s apart, the stub is settled from the status, with one line.
- **A settled link takes no more events** unless the main itself reopened it with `send` or `answer`. Other events for it are counted and reported once.
- **Bad input, position known.** The remote's `feed` never sends a log line over the line limit; it sends its offset range and the reason instead. The puller skips such a range, and a line that arrives whole and is malformed, counts it, stores the range and moves the position past it. So a reconnect does not meet it again, and later lines are still read.
- **Bad input, position unknown.** A stream that breaks the limit itself, with a line that does not end or lines without end, does not come from a sound `feed`. The puller cuts it at the limit, so memory stays bounded, keeps its position, and writes one line that names the machine. It reconnects with the pause of [8.8](#88-outages), where no progress for 5 minutes counts as an outage; the same line is not written again until an event was applied.

### 7.7 Doubts are settled by a verb, not by a snapshot

Phases 5 and 7.

A doubt is a spawn or a request whose local process is dead or gave up. One that is still running is left alone. The puller reads the link table every 2 s and resolves a doubt at once, on a healthy feed too.

`__remote resolve` takes origin keys and request ids. For each, in one step under the origins lock, it answers:

| Answer | When | Meaning |
|---|---|---|
| `applied` | The spawn or request took effect; for a `send` or `answer`, the task carries its id | With its result, such as the task id |
| `refused` | The remote never started it | Recorded, so a command that arrives late does nothing |
| `in progress` | A request that is `started` with a live process | Ask again |
| `unknown` | A `send` or `answer` that died, or came back with an error, and left no id in the task: nobody can say whether the prompt was typed | Final. A late repeat types nothing. The answer says whether the task is over |

### 7.8 Clocks

- News order is log order. No code compares a remote time with a local one.
- The local event carries the main's time. The remote time is kept for display.
- Durations such as `keepFor` and the close time are computed on the remote with the remote's own clock.
- `machine check` warns when the clocks differ by more than a minute, because of commit times and logins.

## 8. Tasks on a machine

### 8.1 Spawn

Phases 7 (kinds that write no code) and 9 (kinds that write code).

1. **Check:** protocol ranges overlap; herdr runs; hooks, agent and its login, and the kind are there; lingering and login shell are right. A refusal names the command to run on the machine. Nothing was written yet.
2. **Allowed repository** ([9.3](remote-runners-security.md#93-what-leaves-the-main)).
3. **Link `preparing`,** with the spawner's pid and start time.
4. **Base push** to `refs/hrk/base/<nonce>` in the kit's repository on the remote. For a code task the main also keeps the base under a ref of its own ([6.5](#65-where-things-are-stored)). The main picks the base as it does today: `--base`, else origin's default branch as last fetched, else the local main or master, else HEAD (`internal/runner/worktree.go:70-76`) [C]. It resolves that once to a commit, and this one commit is what is checked ([10.4](remote-runners-security.md#104-commits-that-are-not-pushed-yet)), pushed, stored in the link, compared with the result, and published under it. The remote creates that repository with `git init` on first use, in `<repositories folder>/<main id>/<name>-<hash>`. The hash covers the main id and the repository's path on the main, so two mains with a repository of the same name never share a repository, and herdr, which builds its worktree path from the folder name, never uses the same worktree path for both.
5. **Stub,** then link `sent`.
6. **`__remote spawn`.** The remote takes the origins lock, writes `reserved` with the request hash, releases the lock, opens or reuses a herdr workspace for the repository (`newTask` requires one), creates the task, and records its id.
7. **Link `linked`.**

The branch name is chosen on the main, from the stub's id or `--branch`. A branch that exists on the main or in this main's repository on the remote is refused, as today.

**A lost answer must not create two runners.** The origin key makes a repeat safe. The puller resolves a `sent` link whose spawner is dead: `applied` links the task, `refused` fails the stub once with "the spawn did not reach box", and a late command then starts nothing. The tunnel test showed that late arrival is real [T]. A spawner that is alive is left alone.

**A killed spawner** leaves a state that the puller or the next command cleans: a `preparing` link with a dead spawner is removed with its base ref, and a stub that exists is failed once. A stub in `starting` for 10 minutes with the link up is one news line.

**Setup on the remote.** Setup commands for the worktree come from the remote's own `worktreeSetup`, keyed by the path that `__remote repo` reports. Commits use the remote user's own git identity; `machine check` reports when none is set. A code spawn warns when the base uses git LFS or submodules, because they do not travel.

### 8.2 What `spawn --machine` refuses

| Refused | Until |
|---|---|
| `--project`, `plan run`, a stage | Not planned |
| `--after`, `--checkout-of`: a queued remote child would have to start from the settle path, which must not wait for the network | Not planned |
| A caller that is itself a runner; a kind the machine does not have; an unready, unreachable, switched-off or quarantined machine; a repository that was not allowed; a shallow or partial clone | Always |
| A local `spawn --after <stub>`, also with other parents. The text says to wait for the `done` and spawn then ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)) | Always |
| A kind that writes code | Phase 9 |
| `--review`, or a kind whose config asks for a review | Phase 11 |

### 8.3 Every remote task gets a worktree, and loses it again

Phases 4 (create), 7 (remove after a task that wrote no code) and 9 (code tasks).

Only kinds `code` and `flow` get a worktree by default (`internal/runner/spawn.go:425`) [C], and the kit's repository on the remote has an empty checkout. So `__remote spawn` forces a worktree from the base ref for every kind. A reviewer is the one exception ([8.7](#87-reviews-run-on-the-remote)).

A worktree runner's tab is not closed by GC today, only its agent quits (`internal/runner/control.go:682-688`) [C], and the kit's repository on the remote has no default branch for the remote's own cleanup verdict (`internal/runner/cleanup.go:737-746`) [C]. Without a rule of its own the remote would keep a workspace, a checkout, a branch and a base ref for every task, for ever.

**A kind that does not write code.** After every ending event (`done`, `failed`, `stopped`), once the outputs were copied or there are none, the main acknowledges. That only marks the task as removable. The remote removes the workspace, the worktree, the branch and the base ref when both are true:

- the task is acknowledged;
- the runner is closed: 30 minutes after it finished, at the `keep` time, or by `keep --off`.

One removal check does it, called from three places: the watcher's `GC` pass, `ack-outputs`, and any `ctl` action that closes a runner, because `keep --off` closes it directly (`internal/runner/control.go:410-427`) [C] and the watcher may have exited by then. The check tests "acknowledged and closed" itself and does not rest on `collectable`. It removes only a clean tree with no commits, and it skips a task that runs in another task's checkout. A dirty tree or unexpected commits are kept and named in the ending line.

Until the runner is closed a `send` reopens the task as it does locally. Removing at once would refuse every follow-up message (`internal/runner/control.go:40`) [C].

**A kind that writes code.** Cleanup is refused until the result is on the main, in the quarantine repository or released. As today it removes only what is merged. For a stub that test runs in the quarantine repository, against the commit of the default branch, so a pull request that was merged on GitHub without a release counts too. After a merge it removes the local branch, the kit's refs in both repositories on the main, the remote worktree, the remote branch and the base refs. A result that is neither merged nor released stays until the user deletes it. The remote part is queued while the machine is unreachable. The remote removes a worktree only when its HEAD equals the tip the main names and the tree is clean; anything else needs the user.

`machine check` shows the free disk and the number of kept worktrees.

### 8.4 Transfers

Phases 6 (outputs), 7 (base), 8 (lifetime limits) and 9 (result).

**Base push:** 120 s at most, inside `spawn`. `hrk machine prepare <machine>` pushes the default branch with no time limit. It needs a repository that was already allowed and decides nothing new, so it is not one of the terminal-only actions.

**What cannot be pushed** [T]. A shallow clone on the main is refused with "run git fetch --unshallow"; the push would be rejected as a shallow update. A partial clone (a promisor remote with a filter) is refused in the same way, because the push would have to download the missing objects first. The repository's `pre-push` hook is not run, so a hook that tests or uploads LFS objects cannot block or redirect the transfer.

**Output copy:** per file, resumable, completed files kept, into the stub's own `out/`. After 3 cut attempts or 5 minutes on one event, the event, a question included, is applied with "outputs missing, still trying" and the copy continues as pending work. Heartbeats run in their own goroutine.

**Result fetch:**

1. Check the free disk.
2. Fetch the one branch into the **quarantine repository** under the state folder, one per repository, as `refs/hrk/result/<stub>`. It borrows the user's object store as an alternate and names only the task's own base as borrowed (`core.alternateRefsPrefixes`) [T], so only the new objects travel, the limit counts only them, and nothing else that the user may delete is needed later. The size limit is watched during the fetch: 2 GB by default, set per machine. It also covers the unpacked size of the tip's tree (the sum of `git ls-tree -r -l`), so a small pack that unpacks to a huge checkout stops here too.
3. Write the tip into the link.

**The fetch ends there.** Nothing enters the user's repository before a person releases the result ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)). The commit count, the marks of the `done` line and the publish check are read in the quarantine repository.

A git fetch cannot resume, so the rule of the output copy applies here too: after 3 cut attempts or 5 minutes on one event, `done` is applied with "branch missing, still trying", later events flow, and the fetch goes on as pending work. When the link is up and the fetch itself fails, `done` is shown, loud, says what is missing and where it is, and the fetch is tried again with a growing pause.

**Limits per stub:** a lifetime limit of events and bytes. Passing it quarantines the machine and writes one line. Lifting the quarantine restarts the counters, or the next event would quarantine it again.

### 8.5 Commands on a stub

Phases 5 (remote), 7 (main) and 9 (cleanup).

| Command | Behaviour |
|---|---|
| `stop` | Sent. While the machine is unreachable it is queued and the command says that the stop is pending; stop is idempotent, so it may be repeated. The stub is `stopped` only after the remote confirmed. A stub that an older binary marked stopped is reconciled: its link is not settled, so a puller is started, and it delivers the stop. No note about files in the main's checkout |
| `report --task` | Refused for every status, before anything is written, naming the machine and `stop`. A stub that an older binary ended or paused this way is reconciled: its status is not the one the puller last wrote, so the puller sets it back from `status`, with one line |
| `send`, `answer` | Synchronous, with a request id, and **never queued**, because a message delivered hours late is worse than one that failed. Repeated with the same id inside 30 s, then "it is not known whether box received this", and the puller resolves the request at once |
| `peek` | Passed through, 15 s limit |
| `keep`, `keep --off` | Passed through; the close time is computed on the remote |
| `list`, `show` | From the stub, with the machine's name and the age of the last contact |
| `cleanup` | The local part at once, the remote part when the machine can be reached ([8.3](#83-every-remote-task-gets-a-worktree-and-loses-it-again)) |
| `review` | Refused until phase 11, then a new reviewer on the remote ([8.7](#87-reviews-run-on-the-remote)) |
| `release` | From phase 9, for a stub that wrote code: imports its result into the user's repository, at a terminal ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)) |
| `focus` | Refused, naming the machine and the remote pane |
| `sync` | Refused. `usage` is not shown for a stub |

**Request states on the remote:** `started` is recorded before acting, `applied`, `failed` or `unknown` after. For a `send` or `answer`, `failed` means that it was refused before herdr was asked to type. Once herdr was asked, an error of any kind is not `failed`: `Send` and `Answer` can type the prompt and then fail to write the state (`internal/runner/control.go:71-109,195-209`) [C]. Such a request becomes `applied` when the task carries its id or the log has its event, else `unknown`. A repeat of the same id gets:

| Recorded state | Answer to a repeat |
|---|---|
| `applied` | `already-applied`, also after `ack-outputs` for its task |
| `failed` | Runs again; nothing was typed |
| `unknown` | `unknown`, and types nothing |
| `started`, its process alive | `in progress`, and runs nothing. The sender asks again inside its 30 s and then reports "unknown" |
| `started`, its process dead | `stop`, `keep` and `cleanup` run again. `send` and `answer` are settled by evidence: `applied` or `unknown` ([8.6](#86-send-and-answer-against-the-feed)) |

### 8.6 `send` and `answer` against the feed

Phases 5 and 7.

The remote writes its `sent` or `answered` event before it answers the command, and waits up to 3 s for the agent's turn (`internal/runner/control.go`, `Send`) [C]. So that event, and even a quick `done`, can reach the puller before the main knows the answer. The remote task may also be done already while the stub on the main is still running. Five rules cover it:

1. **Record first.** Before every `send` or `answer`, whatever the stub's status, the main records the request id in the link, with the sender's pid and start time.
2. **A recorded id always applies.** The remote's event carries the request id. An event whose id is recorded in the link moves a `settled` link back to `linked`, and the events after it apply in order.
3. **A request in flight is left alone.** The puller resolves a recorded request only after its sender wrote "unknown" or is dead, and `resolve` answers `in progress`, not `refused`, for a request that is `started` with a live process.
4. **The task is the evidence.** The remote types the prompt first and writes the task after it (`control.go:71`, `:83-103`; `:195`, `:198`) [C]. For a task with an origin that one write also stores the request id, and when the task was over it is the write that reopens it. On a remote with `KillUserProcesses=yes` the `ctl` process dies with the ssh session when the main gives up, so it can die on either side of that write. `resolve` therefore has two results for a `send` or `answer` that is `started` with a dead process: the task carries the id, or the log has an event with it, and it is `applied`; or neither is there, and it is `unknown`, for good. It is never `refused`. A live process that got an error after herdr was asked to type, or whose write changed nothing, decides in the same way.
5. **A missing event is written before anything follows it.** The process can also die between that write and the `sent` or `answered` event. The remote then writes the event before any other event of that task, before it takes another request for it, and when `resolve` finds it missing: under the events lock, and only when the log has no event with that id. So on the feed a `sent` always comes before the `done` that answers it.

**`unknown` is the end of that request.** The remote takes no late report for it: a task that was not reopened refuses a report, as today (`internal/runner/report.go:128-129`) [C], so no event can follow and nothing has to wait for one. The main prints one line: "it is not known whether box got the message; box did not reopen t57, so a report on it will be refused". For a task that is not over, the second half is left out, because its reports arrive as always. The line also names what to do:

1. `hrk peek t57` shows whether the agent works on the message.
2. When it does: `hrk keep t57`, so that the runner is not closed, and after it finished `hrk send t57` "report again". That message reopens the task and its result arrives as usual.
3. When it does not: `hrk send t57` again.

When the user does nothing, that work is not reported, and the runner is closed about 30 minutes after its agent went idle. Commits it made stay on the remote, because cleanup refuses a worktree that holds more than the fetched tip ([8.3](#83-every-remote-task-gets-a-worktree-and-loses-it-again)).

A recorded id stays in the link until its event was applied or the request ended as `refused` or `unknown`, also after the command itself got its answer. Those two ends change nothing else in the link.

### 8.7 Reviews run on the remote

Phase 11.

A review of a remote task runs on the remote, in the writer's checkout, as a local review does today. It is the same trust domain as the writer, and no fetched code is opened by an agent on the main. A review is one round: the reviewer writes one `review-verdict`, the main sends what must change with `send <writer stub>`, and `review <writer stub>` starts the next round as a keyed spawn request of its own, with a new stub.

**A reviewer asked for at spawn is a real task on the remote from the start.** The remote calls the existing `SpawnReview`, which records the reviewer `queued` behind the writer and in the writer's checkout (`internal/runner/review.go:89-134`) [C], and stores the reviewer's origin key in that task. So nothing new has to start it:

- the writer's follow-up starts it, and the waiting-task sweep of the remote watcher does when that follow-up was lost;
- `stop` on the reviewer's stub stops a real task;
- a writer that fails ends the reviewer through the existing `failDependent`, and its stub becomes `failed` with the remote's reason, as locally;
- its key can be rebuilt from the task.

**On the main** both stubs exist from the spawn on. The spawn answer and `resolve` return both task ids. The reviewer's link is `linked` with the mark `waiting` while `status` shows its task queued, and its stub stays `starting`. The "starting for 10 minutes" line leaves it out only while the writer is not terminal; a reviewer that is still queued 10 minutes after its writer ended is one news line.

**The verdict comes after the `done`.** The remote writes the reviewer's `done` first, and its follow-up then reads the report and writes `review-verdict` (`internal/runner/report.go:205-206,359-363`, `review.go:305-331`) [C]. So a reviewer's link is not settled by `done`: it stays `linked` until the verdict was applied, from the event or from `status`, whichever comes first, and only once. The watcher makes sure that there is one ([7.2](#72-the-watcher-on-the-remote)). A reviewer that failed, was stopped or was never created has no verdict, and its link is settled by that end like any other.

**The verdict is written once.** The follow-up and the watcher can both read the reviewer before either wrote its verdict, and today each would write it and emit an event (`review.go:307-331`) [C]. So `finishReview` tests again inside `Store.Update`, and only the caller that changed an empty verdict emits.

**The verdict is not news.** As for a local review, the `done` line is, and the verdict updates the stub without a line of its own (`internal/wait/wait.go:53`) [C].

**A reviewer wrote no code, whatever its kind says.** It carries the writer's kind (`review.go:106`) [C], so every rule that goes by "a kind that writes code" would hit it by mistake. Its stub gets no result fetch, no publish and no pull request; its outputs are copied and acknowledged; and the removal check of [8.3](#83-every-remote-task-gets-a-worktree-and-loses-it-again) skips it, because the checkout belongs to the writer.

**If the remote dies between creating the writer and the reviewer,** a repeat of the same request with the same hash creates the missing reviewer. When the spawner is dead, `resolve` returns the writer's id and refuses the reviewer's key, and its stub fails once with a line that names `review <writer stub>`.

The spawn check also covers the reviewer's agent, so a missing one refuses the spawn instead of failing hours later. The remote picks that agent by today's rule and checks the one it picked: the agent named at spawn, else `review.agent` of its config, else another harness than the writer's when it is installed, else the writer's harness, on another model where the kit knows one (`internal/runner/review.go:48-69`, `internal/harness/review.go:12-34`) [C]. So another harness is preferred, not promised.

### 8.8 Outages

Phase 8.

**"Unreachable for 5 minutes" means 5 minutes of observed failure or of no progress.** The timer starts at the first failed attempt after a success, and the line is written when a later failed attempt is 5 minutes or more after it. A gap of more than 2 minutes between attempts resets it, so a main that slept writes nothing. The pause between reconnect attempts therefore never exceeds 30 s. A connection that succeeds but makes no progress on a pending event for 5 minutes counts as failure too.

| Event | What the main hears |
|---|---|
| Unreachable for under 5 minutes | Nothing; `list` shows the age of the last contact |
| Unreachable for 5 minutes | One `machine-unreachable` line for each owner with a live stub there. The task stays running |
| Back again | One quiet `machine-back` line, then the missed events |
| The link flaps | At most one line for each outage over 5 minutes |
| The host key is unknown or changed | A line of its own that names the host key; nothing is sent; never "unreachable" |
| ssh authentication fails | A line of its own ([7.1](#71-the-puller-on-the-main)) |
| herdr stopped on the remote | One line with the command to start it |
| The protocol ranges no longer overlap | One line that asks for an upgrade; nothing is applied |
| The agent is gone after a reboot | The remote watcher fails the task, and the stub fails once |

The outage line reaches Telegram under the rule for `failed`, through a notify path that needs no task, and `hrk wait <stub>` shows the lines of its stub's machine. Only the remote hrk, a refused origin key or the user makes a task fail.

### 8.9 Audit

Phase 8.

`machine check <name> --audit` compares the raw remote log and `origins.json`, not the feed, with the main's log, so that it cannot pass by sharing the feed's mistake. A missing, doubled or reordered event is named and the exit code is 1. A clean run exits 0 and prints equal task counts for both machines.

A span it could not compare is named and makes the exit code 1: the remote log was replaced since the last audit, or left-out ranges were merged past their cap. Event types the main does not mirror are counted, not reported as missing. So are events the puller left out on purpose (a bad line, a change already taken from a status reading, an event for a settled link), each found inside an offset range stored in the link file with its reason.

### 8.10 Upgrading a machine

Phase 11. Until then `hrk upgrade` is run by hand on the machine, and `machine check` reports a version difference.

`machine upgrade <name>` reads the protocol range of the target version from `hrk version --json` of the downloaded binary on the remote, before it is installed. It is refused when the ranges would not overlap, naming the side to upgrade first. Otherwise the remote upgrades itself with its existing `hrk upgrade`, both versions are printed, live runners go on, and the puller and the watcher re-execute.

## 11. Invariants

Each one is named by at least one row of the [matrix](remote-runners-matrix.md).

| ID | Invariant |
|---|---|
| I1 | The main's log is the only source of news for `wait`, the hooks and the bridge. |
| I2 | A remote event is appended to the main's log at most once, identified by machine uid, log id, kind, end offset and stub. |
| I3 | A remote event is never skipped: the position moves only after the append is on disk. |
| I4 | When `done` is visible on the main, the outputs and the commits are on the main too, the commits in quarantine until their release, or the line says exactly what is missing and where it is. |
| I5 | An unreachable machine never makes a task fail. Only the remote hrk, a refused origin key, or the user does. |
| I6 | A command whose answer was lost is never repeated without a key that makes repeating safe, and every doubt is resolved: to applied or refused, or, for a `send` or `answer` only, to unknown for good, after which nothing is typed twice. |
| I7 | A stub has the exact shape of [6.4](#64-the-shape-of-a-stub-and-the-guards-it-needs). No remote path, pane or PID is in a field that local code acts on. |
| I8 | No credential passes through the kit, and the remote can open no connection to the main. |
| I9 | Work that exists only on the remote is never deleted before the main has it or the user confirms. |
| I10 | No hook that a turn waits for uses the network. |
| I11 | With no machine registered, behaviour and files are the same as today. |
| I12 | One process per machine applies remote events (the puller, under its lock), in remote log order. |
| I13 | Watchers on the remote do not depend on a connection to the main. |
| I14 | The kit never merges, never force-pushes, and never pushes to a publish target outside a machine's prefix. With `git: none` it never contacts origin from the remote. |
| I15 | A repository is sent to a machine only after it was allowed there, and published only to a recorded target. |
| I16 | Everything a remote sends is data: bounded in size, checked against a schema, cleaned, redacted again, and marked with the machine's name. It never chooses a local path or ref. |
| I17 | A remote command line holds no shell syntax and no user text. |
| I18 | Every hrk process on the main that has an ssh child kills it when it exits or yields, and no hook waits for the network. |
| I19 | A commit fetched from a machine stays out of the user's repository until a person releases it with `hrk release <stub>` at a terminal, which imports exactly the commit it showed. So nothing of the kit can check it out, merge it or run it before. No local task waits for a stub. |
| I20 | Work that can still produce news keeps the main from reporting idle, unless its machine is off or quarantined. All work that still needs the puller, housekeeping included, keeps the puller alive and `machine remove` refused. |
| I21 | Remote locks are taken in one order, origins before events, with a timeout. |
| I22 | The remote hrk never runs `gh`. A pull request is opened only by the main, with the login recorded at spawn, for a commit the main fetched and verified on the publish target, and only when neither that commit nor the workflows of the real repository rule it out ([10.7](remote-runners-security.md#107-when-the-kit-opens-no-pull-request)). |

## 12. Compatibility and switches

### 12.1 Compatibility

- **Unchanged:** cursor files, the offered mark, the Stop hook lease, the prompt hook, the bridge's lease, batch and receipt, and the news line format for existing types. They read the local log, which stays append-only.
- **Changed:** the three places in `internal/wait` ([7.1](#71-the-puller-on-the-main)), and two new news types, `machine-unreachable` and `machine-back`. An older process ignores an unknown type and moves on [C], so it would miss those two lines and nothing else.
- **Older binaries on the main** show pulled news and leave a stub alone, except `stop`, `keep` and `report --task` typed by hand. A stub that one of them stopped or ended is reconciled. They also still accept `--after <stub>`: such a child gets the parent's text unfenced, and fails for good when an older binary marks the stub failed or stopped by hand. It never gets fetched code, which is not in the user's repository.
- **Schema:** the new fields are optional, no existing file changes its format, and `schemaVersion` is not raised. A stub does not count as a live local runner, so it does not block a migration.
- **Report contract:** unchanged at version 3. Runners still call the local `hrk report`.
- **No machine registered:** output and files are the same as today, and no ssh process runs.

### 12.2 Switches

Phases 3 (preview, off) and 7 (quarantine).

- **Preview gate.** Until the soak week passed, `machine add` needs `HRK_REMOTE_PREVIEW=1`. A release cut in between therefore ships no usable half of the feature. The gate is removed in a small pull request of its own after the soak week, not by phase 8 itself: a release cut during the soak must still ship nothing unflagged.
- **Off.** `hrk machine off` writes a flag file in the state folder; `hrk machine on` removes it. Every entry point checks it and the puller reads it in each loop, so it reaches running processes. `HRK_REMOTE=off` in the environment does the same for the process that has it. Off stops contact from the main; the remote watcher keeps its runners healthy, and pending requests wait.
- **Quarantine** is off for one machine. `hrk machine quarantine <name> --off`, on a terminal, lifts it; the puller then continues with no event lost or doubled.
- **Gone.** `machine remove` after the stubs have ended.

## 13. Operating systems

| | Linux | macOS | Windows, WSL2 | Windows, native |
|---|---|---|---|---|
| hrk builds | Yes: amd64 [T], arm64 [T, build only] | Yes: arm64 [T, build only]; amd64 is released too [C] | As Linux [U] | **No** [T]: `syscall.Flock`, `LOCK_EX` and `LOCK_UN` are undefined in `internal/fsutil/lock.go` |
| herdr server | Yes [T] | Yes [D] | As Linux [U] | Yes, x86_64, without direct attach or live handoff [D] |
| ssh server | Usual | Turn on Remote Login [U] | Its own `sshd` inside WSL2 and a reachable port [R] | Windows OpenSSH [D] |
| Runner survives ssh logout | With lingering on and herdr as a user service; needed on systemd [R], still to be seen on a real machine [U] | With herdr under launchd [U] | As Linux, with systemd turned on in `/etc/wsl.conf`; WSL2 may stop when idle [R] | Yes [D] |
| Agent login | File | Keychain, or a file when it refuses over ssh [D] | File | File |
| Sleep | Rare on servers | The watcher holds a sleep assertion while a task is live; a closed laptop lid sleeps anyway [U] | Follows Windows [U] | Follows Windows |
| Memory limits | systemd scopes | Not available [C] | With systemd turned on [U] | Not applicable |

An ssh command often runs with a shorter `PATH` than a terminal. So the machine record stores hrk's absolute path, and `machine check` looks for `herdr`, `git` and the agent in the same kind of session the kit will use. The herdr server also passes its environment to every pane.

**macOS** (phase 12). There is no systemd, so no lingering and no memory scope [C], and no `setsid` command; helpers start through Go's own session attribute or launchd. A launchd user agent ends at a desktop logout and does not start after a reboot until somebody logs in. The platform gate decides between two documented set-ups: a daemon that runs as the user and starts at boot, or a user agent with the stated need for a logged-in session. The sleep assertion is tied to the task, not to the agent's process id, because a handoff replaces that process. `machine check` reports how herdr was started, whether the agent's login works in a non-interactive session and, when not, the login step that works over ssh. `spawn --machine` refuses a Mac whose herdr was started from an ssh session.

**WSL2** (phase 13) takes the Linux path. Its virtual machine can stop when it is idle [R]. The two idle settings (`vmIdleTimeout` and the instance idle timeout) belong in `.wslconfig` in the Windows user's profile. The kit runs inside the distribution and cannot read that file reliably, so `machine check` names WSL2 and prints both settings as "could not verify". A pass on WSL2 does not replace the Linux gate.

**Native Windows** (phase 14) would need another lock implementation, process handling without Unix signals, shell commands other than POSIX `export`, and a Windows release. A decision report comes first: the files that fail to build by cause, what herdr does there, and the cost of a full port, a remote-only port, or nothing. **Without an explicit choice the answer is nothing,** and WSL2 is the documented way.

## 14. Delivery

### 14.1 Phases

One issue and one pull request per phase. Every phase ships alone, has tests and a manual check on a real machine, and can be turned off.

| # | Ships | Production / test lines | Depends on |
|---|---|---|---|
| 1 | This design, the matrix, and the test that ties the matrix to the tests | docs and one test file | - |
| 2 | The [real-agent gate](#143-the-real-agent-gate): evidence, no code | - | - |
| 3 | `machine add, list, check, remove, off, on, adopt`; hardened ssh; pinned route; preview gate; the shared test package; the test-build procedure | 900 / 1500 | 1 |
| 4 | The remote side: `repo`, keyed `spawn`, origins, `hrk __watch`, helpers as user units | 700 / 1200 | 2, 3 |
| 5 | The remote side: `feed`, `status`, `resolve`, `outputs`, `ctl`, `audit` | 720 / 1230 | 4 |
| 6 | Links, stubs, the puller, the apply loop, output copy, the guards for readers | 1000 / 1900 | 5 |
| 7 | `spawn --machine` for research and report tasks; `stop`, `peek`, `send`, `answer`, `keep`; allow, prepare, quarantine | 930 / 1650 | 6 |
| 8 | Outages and audit. Then the soak week. Then a closing pull request that removes the preview gate | 650 / 1300 | 7 |
| 9 | Code tasks with `git: none`: fetch into quarantine before `done`, release, cleanup of both sides | 700 / 1350 | 8 and the soak |
| 10 | `branch` and `full` | 880 / 1600 | 9 |
| 11 | Reviews on the remote; `machine upgrade` | 500 / 900 | 9 |
| 12 | macOS as a remote; the whole suite on macOS CI | 300 / 600 | 9, and a Mac |
| 13 | WSL2 as a Linux remote | 80 / 120 | 9 |
| 14 | Native Windows: a decision report | - | 9 |

Phases 10 to 14 do not depend on each other. A release happens only on the owner's word. Until the closing pull request of phase 8 it ships the feature behind the preview flag only.

### 14.2 Gates

| Gate | Passes when | If it fails |
|---|---|---|
| Design (phase 1) | An independent review has no High or Medium finding; the answer to the pull request question of [10.6](remote-runners-security.md#106-the-pull-request), tried with two accounts, is saved; the owner approved in the issue | Fix the documents and review again. When GitHub refuses the pull request, the owner decides another shape for `full` first |
| Real agent (phase 2): before any pull request of phase 4 or later is merged | The required steps pass on the real machine, each with saved evidence | Stop; correct the design with the evidence |
| Each code phase | Review rounds end with no High or Medium finding; `go vet`, `go test -race ./...`, `golangci-lint run` and `goreleaser check` pass; every row of the phase is `shipped`; the manual checklist passed with a test build | Fix and repeat |
| Soak: after phase 8, before its closing pull request and before phase 9 | One week on one build, behind the flag: 20 or more real tasks, 2 or more real outages over 5 minutes, one sleep of the main, one killed puller, one reboot of the remote, one answered question, no task failed by the link; `machine check --audit` daily with exit 0 and equal counts | Fix, and the week starts again. So does a new build, for any reason |
| GitHub checklist (inside phase 10) | With the machine's deploy key GitHub refuses, or makes harmless, every item of row GM-13; with the main's login the pull request opens | The mode does not ship until documented settings stop it |
| Platform (phases 12, 13) | The real-agent checklist passes on that platform | The platform stays unsupported |

### 14.3 The real-agent gate

By hand, with today's hrk and **a real Claude Code runner logged in to an account of its own**, on a Linux machine with systemd that is reached over a real network. Another agent, or the owner's usual account, does not close the gate. Each step counts only with its saved output and process lists, before and after.

| Step | What to do | Pass when |
|---|---|---|
| 1 | Log the agent in over ssh, without a browser there. Read its login state from a non-interactive ssh command and from a pane of the herdr user service | The login works and both readings agree, or the difference is written down: `machine check` reads the first and the runner uses the second |
| 2 | Look for `hrk`, `herdr`, `git` and the agent in a non-interactive ssh command and in a pane | Found in both, or the missing paths are written down |
| 3a, 3b | herdr started from an ssh session, lingering off, then on. Start a runner, close every session, wait 2 minutes | Recorded: what died |
| 3c | Lingering on and herdr as a user service. The same run | **Required.** The runner finishes and reports with no ssh session open |
| 3d | From a non-interactive ssh command: `systemctl --user is-system-running`, then `systemd-run --user --unit hrk-gate sleep 300`; close the session, look after 2 minutes | **Required.** The user bus is reachable and the unit still runs |
| 4 | A full run: spawn, commit, `report done`, read `events.jsonl` | **Required.** `spawned`, `started`, `prompted`, `done-pending`, `done` |
| 5 | Note the log's size and hash. Cut the network for 10 minutes during the run, from outside the machine, then read from the noted offset | **Required.** Every event once; the hash of the first part is unchanged |
| 6 | A runner blocks on a prompt while no `hrk wait` runs there; wait 5 minutes; then start `hrk wait` | **Required.** Nothing is written before, the event follows after |
| 7 | Kill the agent while no `hrk wait` runs; wait 3 minutes; then run it | **Required.** The task stays `running`, then fails as lost within about a minute |
| 8 | `hrk stop <id> --remove-worktree`, `keep`, `cleanup` there | They work; an `agent_not_ready` is saved |
| 9 | Reboot during a run | **Required.** herdr is back by itself; `hrk wait` reports the runner as lost |
| 10 | `git init` an empty repository, open a herdr workspace on it, push a bare base ref from the main, `hrk spawn --base <ref> --worktree` | **Required.** The worktree is at that commit |
| 11 | Find why `hrk show` counted 3 commits for 2, in 30 minutes at most | The cause, or "not found" |
| 12 | If an API error or a usage limit happens, watch the detached helpers | Recorded |
| 13 | Time one round trip, the first push of this repository, a second push | Numbers |
| 14 | Optional: `herdr machine add` on the main, look at the sidebar | Recorded |

**What a failure means.** Steps 3c, 4 or 5: the architecture rests on these; stop and go back to the design. Step 3d: the helpers of [7.3](#73-helpers-on-a-systemd-remote) need another way to start, such as a unit the user installs once. Steps 6 and 7 the other way round (noticed without a `wait`): the watcher can be smaller. Step 7 or 9 not noticed even by `hrk wait`: the lost-runner rule needs another detection. Step 10: push a branch instead of a bare ref, or give the kit's repository a first commit.

**On which machine.** The owner chose a Linux virtual machine on their Windows laptop, with its own address on the LAN. It closes the gate with step 5 recorded as "LAN" and a connection that dies silently in a NAT recorded as "simulated", once the owner has accepted those two marks. The fallback is a rented machine, which closes it with nothing simulated. A virtual machine on the main's own host can only simulate step 5. A container is a dry run: steps 3c, 5 and 9 do not count there. WSL2 does not count.

### 14.4 How it is tested

- **Unit:** `remote.Client.Exec` is a function field, replaced in tests by one that runs the remote side in-process against a second state folder. `Runner` already takes its store, environment and detached starters as fields (`internal/runner/spawn.go:55-105`) [C].
- **Crashes:** the apply loop and the spawn sequence have named stop points, a function field that a test sets to abort there; a new instance on the same folders then recovers. One test at the next level really kills a built puller.
- **Real ssh in CI:** a helper package `internal/remotetest` (not a `_test.go` file, so other packages can use it) starts `sshd` on a high port with throwaway keys, builds a real `hrk` once per run, puts a fake `herdr` script on the remote side's `PATH`, and runs a TCP proxy that can stall or cut. When `CI` is set and `sshd` is missing, the tests fail instead of skipping. The 30 s and 45 s limits are injectable.
- **Older binaries:** one CI job builds v0.29.0 and runs its `wait`, `stop` and `keep` against a state folder that holds a stub.
- **By hand:** one checklist per phase on a real machine, with a test build at a separate path and a separate `HRK_STATE_DIR` on the main, never the user's working installation. The test main session has a Claude config folder of its own, set up by the test build's `hrk setup --claude-config`: the Stop hook holds the absolute path of the binary that installed it (`internal/install/hooks.go:44-50`) [C], so under the usual folder the released hook would run and the changes in `internal/wait` would never be tried. The evidence records the hook's command line and the version of the binary it names. A redacted summary goes into the pull request.

### 14.5 The matrix and the tests

`TestDesignMatrixNamesExistingTests` fails when a `shipped` row names a test that does not exist, and when a `planned` row's tests all exist, so a phase cannot add its tests and forget the table. A row it cannot read, or a table without its header, is an error too, never skipped, and so is a `shipped` row without a level, and so is a test name that two packages hold. CI runs the tests of the `shipped` rows and requires a pass for each, so a skipped test and a test that was not built both fail. A test that exists for one operating system has it in its row's Level cell, such as `U (macOS)`, and is required on that system's job. Row IDs do not appear in code, test names or commit messages.

### 14.6 Sizes

Phases 3 to 13 are about 7350 production and 13400 test lines, plus or minus 30%. The closest precedent in this repository is #112, durable main news for pi and omp: 2007 production and 2935 test lines for exactly-once delivery with a lease and crash recovery, without a network. Other recent pull requests have 1.4 to 2.8 times as many test lines as production lines. Phase 6 is the largest and the most likely to run over.

### 14.7 Left for later

Not part of any phase:

- not publishing a later result that changes `.github/` while the kit's pull request is open ([10.7](remote-runners-security.md#107-when-the-kit-opens-no-pull-request)): a proposal that needs the owner's word;
- a check that a terminal release does not run under an agent's process tree;
- a command that publishes again by hand after a failed publish;
- `--machine` together with `--after`; `sync` and `usage` on a stub; `--same-repo`.

## 15. Set-up from nothing

For a Linux remote.

1. Create an ordinary user and add a public key made for this machine only.
2. Connect once from a terminal and accept the host key.
3. Install git, herdr, hrk and the agent program, and run `hrk setup`. Log the agent in on the remote.
4. With sudo, once: `loginctl enable-linger <user>`. Set herdr up as a user service, so that it starts after a reboot.
5. On the main: `hrk machine add box --ssh <alias>`, then `hrk machine check box`.
6. In each repository: `hrk machine repo box --allow`, then `hrk machine prepare box`.
7. Optional: `herdr machine add <alias>`, to see the runners in the sidebar.

Use one OS user on the remote per group of repositories that may share credentials.

## 16. Open at design time

Every claim marked **[U]**, and what settles it. A result that contradicts this page is corrected here, in a pull request, before the phase that rests on it.

| Claim | Where | Settled by |
|---|---|---|
| **The main's login can open a pull request whose head is a fork it does not own, and which workflows start then.** Not tried yet: it needs a second GitHub account, which does not exist. Mode `full` has its present shape only if this works. | [10.6](remote-runners-security.md#106-the-pull-request) | Two accounts and a scratch repository, no machine; as soon as the second account exists, and before this design is approved |
| The user bus is reachable from a non-interactive ssh command | [7.3](#73-helpers-on-a-systemd-remote) | Gate step 3d |
| A real agent, its scope and herdr survive the end of every ssh session with lingering and a user service | [7.3](#73-helpers-on-a-systemd-remote), [13](#13-operating-systems) | Gate steps 3a to 3c |
| A real agent behaves over ssh as the stand-in did | [1](#1-summary) | Gate steps 1, 2 and 4 |
| A bare base ref in an empty repository is enough for a real herdr workspace and `hrk spawn` | [8.3](#83-every-remote-task-gets-a-worktree-and-loses-it-again) | Gate step 10 |
| A blocked or lost runner is noticed only by a `wait` or hook on its machine | [7.2](#72-the-watcher-on-the-remote) | Gate steps 6 and 7 |
| Why `hrk show` on the remote counted 3 commits where 2 were expected, with `refs/remotes/origin/main` also pushed. The design avoids depending on it: the main counts commits after the fetch | [9.4](remote-runners-security.md#94-what-comes-back-is-untrusted) | Gate step 11 |
| Why `hrk stop --remove-worktree` failed once with `agent_not_ready` | [8.3](#83-every-remote-task-gets-a-worktree-and-loses-it-again) | Gate step 8 |
| The feed ends within 45 s, and the puller reconnects within about 30 s, on a dead but open connection | [7.4](#74-the-wire-protocol) | Phase 8, row PF-8, and its manual checklist |
| GitHub greets a deploy key with the repository's name and an account key with the user's name, also for two forks behind two host aliases | [10.3](remote-runners-security.md#103-the-key-on-the-machine-is-a-deploy-key-of-the-target) | GitHub checklist, row GM-13 |
| A deploy key on a fork of a private repository of a personal account reaches the fork alone | [10.2](remote-runners-security.md#102-the-publish-target) | GitHub checklist |
| Which workflow files GitHub runs for a pull request from a fork whose branch changes them, and on which runner | [10.7](remote-runners-security.md#107-when-the-kit-opens-no-pull-request), [10.9](remote-runners-security.md#109-what-the-kit-cannot-do) | GitHub checklist |
| macOS: Remote Login, survival of ssh logout under launchd, the sleep assertion | [13](#13-operating-systems) | Platform gate of phase 12; waits for a Mac |
| WSL2: hrk and herdr behave as on Linux, memory scopes work, and what survives when it is idle or Windows sleeps | [13](#13-operating-systems) | Platform gate of phase 13 |
| The line counts of the comparison and of the phases | [5.2](remote-runners-background.md#52-comparison), [14.6](#146-sizes) | Each phase's pull request |

## 17. Accepted limits

Known and accepted. They are not findings.

- The main agent has a shell, so the kit can keep fetched code out of the user's repository but cannot stop an agent that was talked into fetching it by hand, from the quarantine repository or from a fork.
- In mode `none` every result that is to be merged needs one command at a terminal. A yes on Telegram is not enough.
- A `send` that ends unknown while the agent did get the message leaves that work unreported until the user asks for it again.
- An older hrk on the main still accepts `--after <stub>` and puts the parent's text into the child's prompt unfenced.
- A terminal is a hurdle for an agent, not a proof of a person.
- Every agent on a machine holds that machine's credentials. A reviewer on the remote shares the writer's trust.
- No git mode makes fetched code safe for CI. A pull request that the main opens starts the repository's `pull_request` workflows at once.
- The remote's deploy key can move the fork's branch without the kit, also after the pull request was opened.
- Commit messages written on a remote are text the kit does not change.
- The key check sees only the key that ssh picks for the target.
- Nothing is published, and no pull request is opened, while the main is away.
- What a later phase adds to a matrix row that is already shipped is checked by review, not by a machine.
- A large repository is slow to push once. Later pushes send only new commits.
