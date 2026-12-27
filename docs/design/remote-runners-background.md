# Remote runners: background

**Status: design. Not shipped.** Sections 3 to 5 and the appendices of [remote runners](remote-runners.md), which holds the terms and the evidence marks: what was found, and why this shape was chosen.

## 3. What herdr already provides

The test bed was two Docker containers on a private network, ssh alias `rbox`, with a throwaway key.

### 3.1 Capabilities

| Need | Provided | Evidence |
|---|---|---|
| Register a machine | Yes | [T] `herdr machine add rbox --label rbox` with herdr installed remotely: exit 0 in about 0.6 s. It started `herdr server` on the remote, which kept running. |
| Install herdr on the remote | Only interactively | [T] Without herdr on the remote, `machine add` exits 1: "run from an interactive terminal to approve installation; machine was not saved". The interactive install is [D]. |
| Stable machine name | Use the profile id, not the label | [T] The same label was accepted twice; then `--machine rbox` failed with "machine label 'rbox' is ambiguous; use its profile ID" (exit 2). |
| Create a workspace, tab or worktree | Yes | [T] `herdr --machine rbox workspace create`, `tab create --env`, `worktree create --cwd '~/repo' --branch --base`. A relative `--cwd` is refused: "must be absolute or start with ~/". |
| Start and inspect agents | Yes | [T] `herdr --machine rbox agent start`, `agent get`, `agent list`, with the stand-in agent. |
| Read and type into panes | Yes | [T] `herdr --machine rbox pane list`, `pane read`, `pane send-text`, `pane process-info`. |
| Notifications back | To an open herdr window only | [D] Connected machines update agent states and notifications in the sidebar. [T] `notification show` answered `shown:false, reason:disabled` in the headless container. There is no command to call on the main machine. |
| Event stream | Yes, without replay | [D] `events.subscribe` starts at the request, does not replay, and can end with `events_lost`. |
| Copy files | No command found | [D] The CLI reference lists none. Use ssh or git. |
| Report a task's result | No | herdr knows agent states, not hrk's done, question, outputs or decisions. |

Two traps for the kit:

- `herdr --machine rbox pane current --current` returned the pane focused **on the remote**, not the caller's pane [T].
- Pane ids and agent names belong to one server, so two machines can both have `w1:p1` [D].

`session list` and `integration status` are refused through `--machine` (exit 2, "not an API-backed machine command") [T].

### 3.2 Failure and reconnect

| Situation | Behaviour | Evidence |
|---|---|---|
| Network cut | `herdr --machine rbox agent list` and `herdr machine status --json` were **both still hanging when a 25 s limit killed them**. | [T] |
| Network back | The first call worked, in 1.9 s. | [T] |
| Remote herdr server stopped | A `--machine` call exits 1 in 1.2 s. `machine status` says `error`, "remote Herdr server is stopped or incompatible". No automatic restart was seen. | [T] |
| Server started again by hand | 8 panes came back, `agent list` was empty. The agent was a stand-in, so resuming a real agent is not covered. | [T] |
| herdr missing on the remote | Exit 1 in about 0.26 s with plain text, not the JSON error shape. | [T] |
| Lost answer to a change | herdr never repeats a command that may already have changed something, so a failed call does not prove that nothing happened. | [D] |
| Sidebar reconnect | Automatic, with a delay that grows to 2 minutes. The last state stays visible but dimmed. | [D] |

Latency on the container network [T]: 104 to 304 ms per `--machine` call, about 183 ms for plain ssh, 5 to 6 ms for local herdr.

### 3.3 What this means

A saved herdr machine is worth having for the **user**: remote runners appear in the same sidebar. It is not enough for the **kit**, which also needs git, files, process checks, hooks and a log that can be read again after a break. Those need hrk on the remote.

## 4. Where the kit assumes one machine

All [C]. The last column says what this design does. Most rows say "none" because the code runs on the remote as a normal local hrk. [Section 6.4](remote-runners.md#64-the-shape-of-a-stub-and-the-guards-it-needs) lists the guards that code on the main needs for a stub.

### 4.1 Spawn and launch

| Place | Assumption | Change needed |
|---|---|---|
| `internal/runner/spawn.go` `newTask` | Needs `HERDR_ENV=1` and `HERDR_WORKSPACE_ID` in its environment, checks the folder with `os.Stat`, and copies the local `CLAUDE_CONFIG_DIR`. | A remote entry command picks the workspace. The local config folder path is never sent. |
| `spawn.go` `MainOwner`, `checkOwner`, `CallerOwner` | The owner is a path on this machine, `<label>@<path>` for a labelled main, or `project:<name>` (`internal/runner/spawn.go:464-481,668-703`). | The stub keeps the real owner in whichever form, and news is routed by the whole value, not by the path. The remote task records which main it came from. |
| `spawn.go` `startDetached`; `launch.go` `Launch` | The launcher is a local child with a local PID. | None on the remote. A stub has no launcher PID. |
| `launch.go` `openLocation`, `startAgent`, `exportEnv` | Local herdr and a POSIX shell in the pane. | None on Linux and macOS. A blocker for native Windows. |
| `launch.go` `writeRunnerFiles`, `runnerEnv` | Hook files and the hrk path are local. | None: they are written on the remote. |
| `launch.go` `prepareTrust`; `internal/harness/claude.go` `PrepareClaudeTrust`; `codex.go` `PrepareTrust` | Edits the local Claude or Codex configuration. | None: it edits the remote user's configuration. |

### 4.2 Worktrees, branches and git

| Place | Assumption | Change needed |
|---|---|---|
| `internal/runner/worktree.go` `gitOut`, `RepoRoot`, `BranchExists`, `defaultBase` | The repository is a local folder, and `origin/main` was fetched there. | The main picks the base by the same rule, resolves it to one commit and sends that ([8.1](remote-runners.md#81-spawn)). |
| `worktree_setup.go` `setUpWorktree` | Setup commands run here. | They run on the remote, from the remote's own configuration, and need its toolchain. |
| `gitstate.go` `gitState` | Reads the checkout when the runner reports. | None on the remote. Its state is mirrored, and the main counts commits itself after the fetch. |
| `sync.go` `Sync` | Fetches origin and merges into the local worktree. | Refused on a stub. For a local task it cannot resolve unreleased code from a machine, which is not in that repository ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)). |
| `review.go` `SpawnReview`, `prepareReview` | The reviewer opens the writer's checkout. | None on the remote, where the review runs ([8.7](remote-runners.md#87-reviews-run-on-the-remote)). |
| `report.go` `parentInputs` | An `--after` child starts from the parent's **local** branch. | None: a stub is refused as a parent ([9.5](remote-runners-security.md#95-code-from-a-machine-is-held)). |
| `cleanup.go` `Cleanable`, `markRemovedOutside` | A missing worktree path means that someone removed it. | **Dangerous for a stub that carries a remote path.** `Worktree` stays empty on a stub. |
| `cleanup.go` `fetchOrigin`, `defaultBranch` | Local git with local credentials. | None: it runs on the main. |

### 4.3 State, reports and output files

| Place | Assumption | Change needed |
|---|---|---|
| `internal/state/store.go` `nextID` | One counter per state folder, so two machines, or two folders on one machine, both have `t5`. | Never show a remote id as a local one. |
| `internal/fsutil/lock.go` `Lock`; `internal/state/events.go` `Append` | `flock` on a local file system. | None. This is also why sharing the state folder over a network file system is not an option. |
| `report.go` `report` | Writes the task, then appends the event, on the same disk. | The puller keeps this order. |
| `report.go` `validateReport` | `--output` paths exist locally and are stored as absolute paths. | Copy the files and rewrite the paths, for `done`, `failed` and `needs-human`. |
| `report.go` `After`, `startDependents`, `SettleWaiting` | Dependent tasks are in the same store. | None: a stub has no children. |
| `internal/state/heavy.go` `AcquireHeavy` | Heavy-command slots belong to one state folder. | None, and useful: the remote has its own slots. Two state folders on one machine do not share theirs. |

### 4.4 News delivery

| Place | Assumption | Change needed |
|---|---|---|
| `internal/wait/wait.go` `Run`, `runLocked` | Watches the local state folder with fsnotify; the cursor is a byte offset in the local log. | None, because remote events are appended to that log. |
| `wait.go` `backstop.scan` | Starts the agent watchers for running tasks. | Also starts the puller again when a link needs it. |
| `wait.go` `idleLine` | No active task means there is nothing to wait for. | A link that expects news counts as active ([7.1](remote-runners.md#71-the-puller-on-the-main)). |
| `wait.go` `beforeAttach` | Compares event times with a local time. | Stamp the local event with the main's clock. |
| `internal/wait/delivery.go` `AcquireDelivery`, `Prepare`, `Commit`, `logCheckpoint` | The log is append-only, checked by file identity and a hash of its prefix. | None. |
| `internal/cli/main_session.go` `runAutoarmHook`, `autoarmServing`, `takeLease` | One Stop hook per owner on this machine, asked to yield with a local signal. | Starts the puller before its idle check. The lease stays as it is. |
| `internal/cli/main_prompt_news.go` | The UserPromptSubmit hook must finish within 10 s. | None, and it must never use the network. |
| `internal/cli/main_news.go` `register`, `run`; `internal/harness/hrk-runner.ts` | The pi/omp bridge talks to a local child process. | None. |
| `internal/runner/notify.go` `record`, `startDetachedNotify` | The process that records an event hands the Telegram message to a detached `hrk __notify`. | A task with an origin sends nothing from the remote; the puller goes through `record` on the main. |

### 4.5 Control and upkeep

| Place | Assumption | Change needed |
|---|---|---|
| `internal/runner/control.go` `Send`, `Answer`, `Peek`, `Keep`, `Stop` | The pane is on the local herdr. `liveTask` refuses a task without a pane. | Pass through to the remote hrk ([8.5](remote-runners.md#85-commands-on-a-stub)). |
| `control.go` `Focus` | Switches the local herdr view. | Refuse, and name the machine and pane. |
| `control.go` `GC`, `closeRunner`, `quitAgent` | Closes local tabs. | The watcher runs GC on the remote ([7.2](remote-runners.md#72-the-watcher-on-the-remote)). |
| `internal/runner/backstop.go` `CheckLost`, `lostReason` | A pane that herdr does not know means a lost runner. An unreachable herdr gives no verdict. | Keep the second rule and extend it to an unreachable machine. |
| `backstop.go` `CheckLaunch` | Signals a local PID and compares a local deadline. | Both stay empty on a stub. |
| `backstop.go` `WatchAgent`; `stall.go` `WatchProgress`; `pending_done.go` `WatchPendingDone` | Run only inside a `wait` or a Stop hook on the same machine. | The watcher runs them on the remote. |
| `fallback.go` `switchAgent` | The other account's config folder is local. | The remote uses its own fallback list. |
| `usage.go` `ReadUsage` | Reads transcripts from local paths. | Not shown for a stub. |
| `procs.go` `procEnviron`; `memscope.go` `enterScope` | `/proc` and systemd on Linux. | None. Memory limits are Linux only today as well. |
| `internal/cli/upgrade.go`; `internal/upgrade/upgrade.go` `ArchiveName` | Replaces the local binary. | `machine upgrade`, and a protocol check before every spawn. |

### 4.6 Accounts, credentials and clocks

- **`CLAUDE_CONFIG_DIR`** is an absolute path that names a Claude account on this machine. The same path on the remote is missing or belongs to another account.
- **Git credentials** are the user's own on this machine. With `git: none` the remote needs none.
- **Clocks** are compared in `beforeAttach`, in `CheckLaunch`, and in the keep and GC times. Each comparison is safe on one machine and wrong across two.

### 4.7 A useful property of stubs

A task with no pane id, no worktree, no launcher PID and no launch deadline is ignored by every local watcher: `scan`, `CheckLost`, `CheckLaunch`, `collectable` and `Cleanable` all skip it [C]. An older hrk process that still runs after an upgrade therefore cannot fail, close or clean up a remote task by mistake. The stub's shape relies on this.

## 5. The architecture, and what it was chosen over

### 5.1 The choices

**A. State on the main, runner calls back.** The task, log and outputs exist only on the main, which drives remote panes with `herdr --machine`. On the remote, `hrk report` and the hooks reach the main through a reverse ssh tunnel.

**A2. As A, with an outbox.** The remote writes each report to a local file and the main collects it.

**B. Each machine keeps its own state, the main pulls.** The remote has a full hrk. The main has a stub and copies events by offset. **Chosen.**

**C. No kit change.** Open the remote as a saved herdr machine and start a second main there. This works with today's software, but its news reaches that second main only. It is the baseline to beat, and the fallback if this feature is not built.

### 5.2 Comparison

| | A. Callback | A2. Outbox | B. Pull from a remote hrk |
|---|---|---|---|
| Depends most on | A live tunnel at the moment of each report and hook. | Making every launch step remote: git, files, trust, hooks and process checks. | Compatible hrk versions on both machines. |
| Fails first when | The link drops during a report. [T] The caller timed out and the message still arrived later. | A launch step is run on the wrong machine, or the link drops halfway through a launch. | The remote herdr server stops, or versions drift apart. |
| Worst plausible case | A runner finishes, its report is lost or doubled, and its worktree sits on a machine nobody looks at. Blocked hooks can also stall the agent. | A half-created remote worktree with no owner, and local cleanup acting on a remote path. | The main shows old state for as long as the link is down. Work and reports are safe on the remote disk unless that disk is lost. |
| Loss | Possible without an outbox. | No, once the outbox is written. | No: the log is on disk and read again from an offset. |
| Partition | The runner cannot report or ask. | The runner reports; launch and control stop. | The runner reports; control stops. |
| Duplicates | Needs an id on every message. | Needs an id on every message. | Avoided by the remote log offset. |
| Security | The remote can reach the main. **Worst.** | Main to remote only. | Main to remote only. |
| Production code [U] | 3000 to 4000 lines, touching most of `internal/runner`. | 2800 to 3800 lines. | About 2150 lines, mostly new files. |
| Set-up per machine | herdr, agent, small helper. | herdr, agent, small helper. | herdr, agent, hrk. |

The line counts compare the three choices with each other, in one early estimate of the same kind for each. [Section 14.6](remote-runners.md#146-sizes) has the current numbers for B.

**Why B.** A and A2 need every row of sections 4.1 to 4.3 rewritten for a remote. B needs those rows to stay as they are and adds one new path. Its cost is a second hrk installation, which a version check covers. If hrk could not be installed on the remote, A2 would be the only option left.

### 5.3 Getting the repository there and the results back

| Way | Needs | Good | Bad |
|---|---|---|---|
| **Push the base commit and fetch the result over the same ssh** (recommended) | git on both machines | No origin or GitHub credential on the remote. Works for unpushed commits. Tested. | The first push sends the full history of the base commit. |
| Clone from origin on the remote | A deploy key or token there | Familiar, and lets the runner fetch by itself | A git credential on the remote. Local commits are missing until pushed. |
| Result through a branch on origin | Write access from the remote | The main needs no direct link to fetch it | Publishes unfinished work. The kit does not push to origin today. |
| `git bundle` files | Any file copy | Works without a live link | Extra steps for the same content. Keep as a manual rescue. |

Tested [T]:

- `git push ssh://rbox/~/repo2 HEAD:refs/hrk/base/t57` into an empty `git init` repository, then `hrk spawn --base refs/hrk/base/t57 --branch hrk/t57-x`. A second push changed nothing.
- `git fetch ssh://rbox/~/repo2 refs/heads/X:refs/heads/X` brought the branch back. A diverged local branch was rejected as non-fast-forward, so nothing was overwritten.

**What does not travel:** uncommitted changes in either direction, ignored files such as `.env`, `node_modules` and build output, git LFS objects, and submodules. A project that needs these needs setup on the remote.

## Appendix A. What was run

Two containers with ubuntu:24.04, user `dev`, herdr 0.9.5 and hrk 0.29.0 in both, ssh alias `rbox`, on a private Docker network. Both and the network were removed afterwards. The agent was a stand-in script, not a real one.

| Test | Command, shortened | Result |
|---|---|---|
| Register | `herdr machine add rbox --label rbox` | Exit 0, about 0.6 s |
| Control through herdr | `herdr --machine rbox workspace / tab / worktree / agent / pane ...` | Work; remote ids are returned |
| Full run over ssh | `ssh rbox 'HERDR_ENV=1 HERDR_WORKSPACE_ID=<ws> hrk spawn --kind code --stdin'` | Worktree, commit, report, output and events |
| Question and answer | `hrk peek`, `hrk answer`, `hrk send` over ssh | Work |
| Partition | `docker network disconnect`, wait, `connect`, then `tail -c +<offset>` of the remote log | Six events: spawned, claude-trusted, started, prompted, done-pending, done |
| Callback during the cut | A unix socket over `ssh -R` | The caller timed out after 8 s; the message arrived after the reconnect |
| herdr during the cut | `herdr --machine rbox agent list`, `herdr machine status --json` | Both hung until the 25 s limit |
| Feed connection | A follower with `ServerAliveInterval=3`, `ServerAliveCountMax=2` | Main side noticed in 12 s; the remote process stayed |
| Survival | A `setsid` process started over ssh | Outlived the ssh session |
| Base commit | `git push ssh://rbox/~/repo2 HEAD:refs/hrk/base/t57`, `hrk spawn --base refs/hrk/base/t57` | Work without origin on the remote |
| Result | `git fetch ssh://rbox/~/repo2 refs/heads/X:refs/heads/X` | Works; a diverged branch is refused |
| Outputs | `tar` of `out/` over ssh | Works |
| Builds | `GOOS`/`GOARCH` builds through `hrk heavy` | linux/arm64 and darwin/arm64 build; windows/amd64 fails |

The quarantine of [9.5](remote-runners-security.md#95-code-from-a-machine-is-held) was tried later, on one host with git 2.43 and three local repositories. A result of commits A and B was fetched into a bare repository that borrows the user's objects. In the user's repository `git worktree add` and `git merge` refused A and B by id ("invalid reference", "not something we can merge"). A file that A added and B removed was missing from the diffstat and present in the list by commit. After every branch that held the base was deleted and `git gc --prune=now` ran, the base ref still kept the quarantine repository whole, and the import by commit id worked.

The git command lines of [9.1](remote-runners-security.md#91-connections-and-keys) and the refusal of a push from a shallow clone were tried with git 2.43.

## Appendix B. Not shown by these tests

- **Reading the log twice without duplicates.** It was read once from the saved offset. The rule in [7.5](remote-runners.md#75-applying-one-event) is a design.
- **Noticing a lost agent on the remote.** After the agent's process was killed, the task still read `running` about 5 s later. The `wait` started then returned at once with older news, so this test decided nothing.
- **`keep` and `cleanup` on the remote.** Not run.
- **A real Claude or Codex, macOS, Windows, WSL2, `enable-linger`, a reboot, and the interactive herdr install.** Not run.
