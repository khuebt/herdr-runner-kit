# Architecture

This page is for contributors. It describes how the kit's Go packages are layered, which package may import which, and how to add a harness, a backend, a notifier, a workflow or a command without touching the core.

The core (task store, runner lifecycle, wait, CLI) should not change when an integration is added. The boundary tests in [`internal/archtest`](../internal/archtest/arch_test.go) enforce the tables below; change the test and this page together.

## Layers

| Layer | Packages | May import | Rule |
|---|---|---|---|
| Data | `task`, `state`, `config`, `buildinfo`, `fsutil`, `redact`, `skill` | each other only | No integration package. `task` keeps the harness names and one data table (effort levels, whether a model is required). `skill` embeds the skill files `setup` installs. |
| Core lifecycle | `runner`, `wait` | data, each other, `harness` (the port), `herdr`, `telegram`, `planrun`, `project` | Never names a harness. `herdr` and `telegram` are allowed as concrete clients and are the next seams. |
| Harness port and adapters | `harness` | `task`, `fsutil` | One file per harness (`claude.go`, `codex.go`, and `pi.go`, which registers pi and omp as two variants of one implementation) plus `harness.go`: the `Adapter` interface, the registry and shared helpers. Never imports the core. |
| Integrations | `herdr`, `telegram`, `install`, `upgrade` | data only | Concrete clients. An interface is introduced when a second implementation arrives, not before. |
| Workflows | `project`, `planrun` | data, `harness`, `herdr` | Built on the runner's task model; they never reach into runner internals. |
| Composition root | `cli`, `cmd/hrk` | everything | Wires concrete clients into the core; the only place that may know every package. |

All packages live under `internal/`, except `cmd/hrk` and `skill` at the repository root.

## Dependency rules

1. A package imports only what its layer allows. A new internal package needs a row in the layer table first.
2. Outside `internal/harness` and `internal/task`, no code names a harness constant other than `task.Claude` (so no `task.Codex`, `task.Pi` or `task.Omp`), and `task.Claude` appears only in the allowlisted Claude-only features below. The core lifecycle packages also never spell a harness name as a string, such as `"codex"`. Test files are exempt.
3. `internal/harness` imports no core package (`runner`, `wait`, `state`, `config`, `cli`).
4. A file two processes can rewrite (kit state, the user's Claude and Codex config, plan and phase files) goes through `fsutil.Lock` and `fsutil.Update`, or `fsutil.CreateExclusive` when it is only created. The rule and the lock order are in [State model](state-model.md#shared-files-and-locks).

### Claude-only features

Claude configuration remains a harness-specific feature. Each allowlist entry in the boundary test carries its reason; a new entry needs one too. Main launch decisions live in `harness/main.go`, without extending this allowlist or using runner launch policy.

| Where | Why |
|---|---|
| `runner/fallback.go` `agentKey` | A Claude config folder is part of a Claude agent's identity in `quotaFallback`. |
| `runner/spawn.go` `newTask` | `--claude-config` applies to Claude runners only. |
| `config/config.go` `Validate` | `quotaFallback[].claudeConfig` applies to Claude agents only. |
| `cli/doctor.go` `runnerClaudeConfigs` | Doctor checks the Claude config folders that Claude tasks recorded. |
| `project/templates.go` `RenderOutputs` | Output paths render no skill, so any harness gives the same paths. |

### Main sessions

The public main-session launcher (`hrk main`) defaults to Claude Code and also accepts `--agent pi` or `--agent omp`, with optional model and effort in the existing agent-spec syntax. Bare pi/omp use runtime defaults only for main sessions; runner specs still require a model. Codex main and effort-only pi/omp specs are rejected. `harness.ParseMainSpec` and `harness.MainArgs` own these decisions, including pi's `-e`/`--session` and omp's `--hook`/`--resume`. The CLI composes paths and environment and uses `LookPath` and `syscall.Exec`. Claude keeps its settings, channels, installed prompt and Telegram credential resolution. Main launch never uses runner approval flags, input locks or the omp runner overlay.

Pi/omp mains require terminal stdin and stdout. Both launch and print materialize the embedded extension, main prompt and references under a content-versioned `main-runtime` directory in kit state, independently of Claude setup. A new launch reserves an exclusive empty `main-transcripts` file with mode 0600; the runtime creates its ID and header. Pi/omp run with umask 077 so runtime replacements and child-created files stay private. Failed exec removes only its still-empty reservation. The bridge verifies the runtime header and syncs the file and parent directory before recording the session. Resume never recreates a missing transcript.

The selected harness, fixed owner and a fresh per-launch nonce travel in `HRK_MAIN_HARNESS`, `HRK_MAIN_OWNER` and `HRK_MAIN_NONCE`. Reconnects and extension reloads retain that nonce; leases also verify PID and process-start identity. Printed commands quote each argument and establish the actual runtime PID when executed. Pi/omp discard inherited `CLAUDE_CODE_SESSION_ID` so child commands cannot select a Claude owner accidentally. Existing owner context survives shell directory changes; `--project` attachments use that same owner. `hrk main --name <label>` makes the owner `<label>@<repository root>` for Claude and pi/omp alike; it is an opaque string everywhere the owner is stored or hashed (cursor, lease, attached projects, tasks, events), so no schema changed. `task.SplitOwner` and `task.OwnerRoot` own the split, from the text alone: a valid label, `@`, then an absolute path. Folder owners are absolute paths and project owners start with `project:`, so no folder created before or after a claim can share a labelled owner, and no call site stats the filesystem to tell them apart. Only three sites read the root: `spawn --owner` stats it, `wait.attach` gives a labelled owner no project by repository containment, and `list`/`cleanup`/`gc` from a shell match every label of the folder's root. `hrk main --exec` of a labelled owner records its PID and process start in `main-live-<CursorName(owner)>.json` (exec keeps the PID), and launching a label is refused while that process, or the process of a pi/omp delivery lease, still runs, by the same `wait.ProcessStart` identity check the lease uses. The check and the record hold the owner's own `main-live-<CursorName(owner)>.lock`, never the shared cursor lock, before the attached projects change; a record that cannot be read is an error. Attaching projects gives an owner without a cursor its cursor at the end of the log, so its first wait gets the news written after the attach; `InitCursor` creates the file only if it is still absent (`fsutil.CreateExclusive`), so a late initialiser never rewinds a cursor a delivery moved. A review of a project task reports to `project:<name>` unless the writer's spawn named `--owner`, and a reviewed plan's `plan-done` takes its phase tasks' owner whichever follow-up emits it; a labelled Claude main starts the Telegram channel only with `--telegram`. Outgoing Telegram stays in the kit resolver, without injecting its configured token into pi/omp. Incoming Telegram remains unsupported there.

Explicit pi/omp resume resolves a registered ID or path first, then a matching harness identity from `herdr pane get`, then the newest registration for the same harness, owner and canonical cwd. Without `--name`, every label of the owner's root is eligible and the resumed session's recorded owner is exported; picking the newest among several labels is refused with the labels listed. Claude resume likewise exports the owner recorded for the session ID and refuses a contradicting `--name`. Pane IDs and paths retain their `kind` discriminator. Unmatched or wrong-harness pane metadata falls back to the registry; explicit unknown or ambiguous references fail. The selected file must exist and pass header ID/cwd validation and sync before launch. Every resume reloads the selected spec and embedded assets. No resume argv is sent to Herdr, and automatic Herdr restore is outside this contract.

`main-sessions` retains Claude main sessions as tab-separated ID, transcript path and owner. Old ID-only and ID/transcript records remain readable. Retention groups records by transcript folder and owner, so the launch record of a labelled main is not pushed out by the other mains of its folder. Its records keep an empty harness discriminator and support Claude registration, restored-session lookup and newest-session resume. For a launch with `HRK_MAIN`, the Stop hook and owner lookup verify process ancestry and compare the current Claude session ID with `HRK_MAIN_SESSION_ID` when the launch knows it; a session that `main-parked` links to that ID also passes (`runner.launchSession`). A verified launch can use `HRK_MAIN_OWNER` before registration. A restored session without `HRK_MAIN` looks up its owner by its recorded session ID. A main that Claude parked as a background job runs as a new session in a `claude bg-spare` process that the per-config Claude daemon forked in advance, so the job's `HRK_MAIN`, `HRK_MAIN_SESSION_ID` and `HRK_MAIN_OWNER` are those of the session that started the daemon, not of the main that was parked. A daemon that a runner started hands its spares that runner's `HRK_TASK` instead, and `HRK_TASK` is equally the daemon's there. These variables are untrusted in a job, the launch checks above refuse it, and the runner guards of the hooks, `wait`, `spawn`, `doctor`, `report`, `heavy` and the project-changing commands (`runner.InsideRunner`) let the link decide first, so a parked runner, whose original is never a listed main, stays a runner. `runner.ParkedMainOf` links the job from Claude's own session files instead. The job's file (`~/.claude*/sessions/<pid>.json`) must be `kind` `bg` with a `jobId`, and `CLAUDE_JOB_DIR` must name that job when set. Then either the session file of a listed main names that `jobId` as its `parkedJobId` (`hrk main --exec` lists its session and owner before it starts Claude, so a main parked before its first turn is listed), or an earlier hook linked the job to its original in `main-parked`, a file beside `main-sessions` (lines of job ID and original ID under their own lock, atomic write, dropped when `main-sessions` no longer lists the job) while `CLAUDE_JOB_DIR` still names the job. The link survives the exit of the original, when Claude removes the original's session file. The Stop hook, the prompt news hook, `wait` and `spawn` treat such a job as that main; the hooks list it in `main-sessions` with the original's owner and record the link. A job whose original exited before any hook served it is not supported: only the daemon's environment is left to tie it to a main, and trusting it would serve every other job of the daemon (a parked runner, a main of another folder) as the daemon starter's main, and let that impostor take the cursor and so the real main's wakes. `/clear` in a Claude main starts a new session ID in the same process, which the launch checks would refuse; the `SessionStart(clear)` hook (`__mainclear`), when `HRK_MAIN` names the Claude process running it and no `HRK_TASK` is set, lists the new ID with the launch session's owner and links it to `HRK_MAIN_SESSION_ID` in `main-parked`, and the launch checks accept a session linked to that ID. `spawn` and `doctor` warn in a Claude session that is no registered main, and the fix is `hrk main --exec --resume`.

Typed main identities use `(harness, sessionId)` in the version-1 `main-sessions.json` companion, guarded by `main-sessions.json.lock` and atomic writes. Each record stores `sessionFile` (the existing Go `Transcript` field), canonical `cwd`, fixed `owner`, `updatedAt`, and optional `paneId`. Registration validates harness names against `task.Harnesses`, absolute clean paths, owners and control characters, resolves cwd symlinks, and rejects changes to an existing identity's owner. A session file need not exist to retain its identity. Typed retention keeps the newest four per harness/owner/cwd and at most 64 overall, separately from the unchanged legacy 4/8/64 bounds. Old binaries ignore the companion file.

`RecordTypedMainSession` upserts typed records; `TypedMainSessions` and `ReadMainSessions` return errors for malformed or unsupported-version metadata, so future resume/bridge callers cannot silently select another session. `MainSessions` keeps a best-effort merged projection for existing consumers, including runner owner validation; Claude-specific helpers remain isolated. Corrupt metadata is never rewritten or deleted by registration.

## Durable main news

Pi/omp delivery is separate from the runner input lock and Claude Stop hook. Its owners are the [delivery core](../internal/wait/delivery.go), [durable owner state](../internal/state/main_news.go), [child bridge](../internal/cli/main_news.go), [transcript verifier](../internal/harness/main_transcript.go) and [TUI extension](../internal/harness/hrk-main.ts). The [embedded main instructions](../skill/references/commands.md) define the model-facing contract.

One lease per fixed owner prevents competing mains and legacy waits from consuming the same cursor. PID/start identity and the launch nonce fence stale children; a generation fences callbacks across session changes and reloads. The bridge exits when its parent dies and releases its cursor lock on shutdown. Idle maintenance does not start model turns or reset the quiet-news deadline.

Preparing news persists an immutable batch ID, digest, lines and original transcript target before delivery. The cursor advances only after the bridge verifies the matching physical `hrk-news` entry and syncs the transcript and its directory. ACK loss reuses the same batch and receipt. An attempted append with no receipt cannot be replayed while its original process might still append; reconnect/reload stays receipt-only. Full exit and explicit resume permit reconciliation against the original target before retrying. Corrupt or uncertain pending state is an error, never permission to delete it and advance.

Receipt checks cover physical history, including entries outside the active branch or compaction context. Branch/fork copies of a historical receipt do not constitute another delivery. A session switch cannot retarget pending news, and a branch change can leave delivered news out of the active model context without authorizing another append. This contract proves transcript persistence, not model consumption, relay or action.

State locations under the kit state directory are `main-news-<cursor>.json` for lease/pending/ACK state, `main-sessions.json` for typed session registration, `main-transcripts/` for new transcripts and `main-runtime/` for content-versioned assets. The linked owners define formats and validation; these are not hand-editable recovery controls. Keep the target transcript and pending state together. User recovery instructions live in [setup](setup.md#explicit-recovery-after-a-reboot).

## The harness seam

`harness.Adapter` holds every per-harness decision. The core asks the adapter and acts on the answer:

| Decision | Adapter method |
|---|---|
| Launch argv, herdr kind, skill syntax, first prompt | `LaunchArgs`, `HerdrKind`, `RenderSkill`, `FirstPrompt` |
| Per-task runner files (Claude: `claude-settings.json` with the hooks and the denied tools, `contract.md`; pi and omp: `contract.md`, the runner extension `hrk-runner.ts`, and for omp `omp-runner.yml`) | `Files`; the core writes them into the task folder with mode 0600 |
| Folder trust before launch | `PrepareTrust`, which returns the event to record |
| Startup and exit dialogs, screen reading, retries, usage limit on screen, context footer | `Dialogs`, `ExitKeys`, `ProgressText`, `ShowsRetry`, `ShowsUsageLimit`, `ContextLeft`, `SelfResolvingPrompts` |
| Reading a turn end | `ReadTurnEnd` returns a `TurnSignal`: ignore, thread, confirmed limit, limit on screen, background work, context left |
| Token usage of a task's sessions | `Usage` reads the transcripts the hooks named, and `TurnWritten` says whether one holds its latest turn to the end; Claude reads its JSONL transcripts and every `agent-*.jsonl` under their `subagents/`, Workflow agents included, the others return nil until their session files are confirmed |
| How the hook gets its input and answers | `HookPayload`, `HookTranscript`, `HookReply`, `NudgeInHook`, `SessionContext` |
| Background work before a sync | `WorksInBackground` |
| Whether a done waits for the turn end, and the agent's working status line | `DoneAtTurnEnd`, `ShowsWorking` |
| Whether the runner's input can be locked, how to clear it, and the prompt gate's reading and reply | `LocksInput`, `ClearInputKeys`, `GatePrompt`, `GateBlock`, `GateTokenMatcher` |
| What doctor checks | `Checks`: binary, flags, herdr integration, required or not |

`TurnEnd` keeps one order of checks for every harness: a confirmed limit, an ignored turn, the thread, a held done or a queued message, a limit on screen, low context, background work, and only then the nudge.

Token usage comes from the transcripts, never from the screen. The kit adds the transcript a hook names (`HookTranscript`) to the task's `transcripts`, with its harness, once, whatever the attempt: at session start (Claude's prompt gate, which runs whether input is locked or open) and again at each turn end, before the attempt check, so a session that hands off inside its first turn is still counted; a handoff attempt or an agent switch adds its own session. At a turn end of a finished task (the turn after the report holds its last calls) and when `closeRunner` has ended the agent, `refreshUsage` reads them all through each harness's `Usage` and stores `usage` on the task. Claude writes a turn's closing reply only after its Stop hooks return, so when the adapter's `TurnWritten` says the last transcript, the current session's, still ends on a tool call, the turn end skips its own read and starts a detached `hrk __usage <id>`, which waits up to 30 s for the reply and stores the usage. Reading is best effort: a missing or unreadable transcript leaves the stored usage and never fails a hook, a report or a close. `hrk usage` reads the transcripts live, and main sessions through the transcript the auto re-arm hook records beside each id in `main-sessions`. The numbers appear in `show`, `events --learning`, the plan-run report and `hrk usage`, never on a wake line or in Telegram.

Main usage dispatches through `harness.MainUsage`, which normalizes an empty legacy harness to Claude and uses the adapter's `Usage`. Its support flag distinguishes an unsupported parser from an unreadable transcript. Pi/omp mains remain visible as `not supported` with JSON `usage: null`, including with a time window: registration time cannot establish when calls occurred. With unsupported mains, owner groups and the top-level JSON include `unsupported` counts and `status` (`partial` when some usage was measured, otherwise `not supported`). An entirely unmeasured total is `null`; a mixed total sums only measured usage. Text output states the same limitation. Claude-only output retains its existing shape, including the empty total. `usage --main` reports corrupt typed metadata as an error rather than omitting sessions. Runner billing parsers are unchanged.

The runner's Codex thread is the first one that ends a turn, so `ReadTurnEnd` ignores a notify from a subagent thread, found by `parent_thread_id` in the first line of its rollout under `$CODEX_HOME/sessions`; otherwise a subagent that finishes first would take the thread, and every turn end of the runner itself would be ignored.

A done becomes final when the runner reports it, unless the adapter's `DoneAtTurnEnd` is true (Codex and Claude). Then a done the runner reports from its session is held on the task as `pendingDone`, the task stays `running`, and only a `done-pending` progress event is written. The turn end makes it final through the normal report path: a fresh git snapshot, the `done` news and the dependents. A `send` while the agent works (herdr says `working`, or `ShowsWorking` sees the status line), or while the task holds a done, records `queuedSend` before it types the prompt, and takes it back if the prompt fails. Codex adds such a message to the running turn, so at the turn end a done reported after the send counts, while one reported before it is superseded (`done-superseded`) and the turn is nudged as unreported; the runner reports again on the message. If no turn end comes, `wait`'s `WatchPendingDone` makes a done older than 2 minutes final once herdr sees the agent idle on two reads 5 s apart with no status line on screen. A held done that no message superseded also becomes final when the agent or its pane goes away, or when a usage limit would hand the task to a fallback: the work is finished, so the task neither fails nor runs again. A Claude turn end whose Stop input lists running background work that ends (any `background_tasks` type but `shell`, `monitor` and Claude's own housekeeping, such as `subagent` or `workflow`) leaves the done held, because its result wakes the runner for another turn. `WatchPendingDone` keeps off such a done until 30 minutes, then makes it final with a `done-hold-timeout` event unless a turn is running. herdr reports Claude `working` while it waits for a subagent, so the kit tracks turns itself: the prompt gate, which also lets through the `<task-notification>` that wakes Claude, records `turnStart` on the held done, and the next turn end clears it. An interrupted turn fires no Stop, so at 30 minutes a `turnStart` no turn end cleared yields to herdr seeing the agent idle on two reads 5 s apart. The watcher finishes only the done it judged, matched by its `since` and `turnStart`; a context handoff is refused while a done is held. A background shell or monitor does not hold it, and neither does an input without the list. A manual report, and every report of pi and omp, is final at once.

Every prompt the kit types goes through one helper, `typePrompt` (internal/runner/prompt_type.go): the first prompt, `send`, `answer`, stall nudges and resumes, handoff requests and typed turn-end nudges. When the task was spawned with `runnerInput: locked` and the adapter's `LocksInput` is true (Claude, Codex, pi and omp), it sends `ClearInputKeys`, adds a one-time token to `tasks/<id>/prompt-tokens` (an expiry 30 s ahead, one per line, under `prompt-tokens.lock`), and then types the prompt; a prompt herdr fails to type takes its token back. An expired token stays on file until the gate lets a submit through: while any token is unused, the kit's last prompt never reached the gate (its Enter was lost), so the next prompt skips the clear keys and goes in joined to it. The agent's prompt-submit hook, `hrk __prompt-gate`, lets a submit through when `GatePrompt` says the agent wrote it, or when it takes a token, and otherwise prints `GateBlock` and writes an `input-blocked` event. A token, not the prompt's text, because Claude rewrites pastes. The gate fails open on its own errors. For pi and omp the caller is the runner extension's `input` handler (and pi's `user_bash`), which runs the gate with a 2 s timeout and drops the prompt with a warning when the gate prints a reason; anything else, including a failed gate, lets it through.

Codex's session-flag prompt hook is trusted for its exact normalized definition with a runtime `hooks.state` override. The first prompt probes the hook with a fresh token, dropping tokens from earlier attempts. The gate records `inputGateAttempt` when it consumes a token; `InputLocked` requires this to match the current attempt. After the first turn-start check, an unconfirmed gate disables `inputLocked` and the `started` line reports input open, so later prompts never merge old pending text when the hook was skipped. It checks queued steers after tools finish, so its gate consumes a pending token, even after expiry, only if the submitted text matches the stored kit prompt after paste whitespace normalization. The prompt is stored before typing, and a failed replacement restores the previous pending prompt. Other harnesses keep the 30-second token rule.

## Extension recipes

### Add a harness

1. Add a row to the harness table in `internal/task/agent_spec.go`: name, effort levels, whether a model is required.
2. Add `internal/harness/<name>.go` implementing `Adapter`, and register it in `adapters` in `harness.go`, in the same order as the task table.
3. Add screen captures and hook payloads under `internal/harness/testdata` and tests against them.
4. Document the agent spec in [configuration](config.md) and [commands](commands.md).

Nothing in `runner`, `wait`, `cli` or `config` changes. The registry test fails until the task table and the adapters name the same harnesses in the same order.

### Add a backend or a notifier

herdr (the terminal backend) and Telegram (the notifier) are concrete clients with one implementation each. When a second one is needed, such as Orca for the backend or another chat for the notifier:

1. Define the interface in the core package that uses it, holding only the methods the core calls today.
2. Make the existing client satisfy it unchanged, then add the second implementation as its own integration package.
3. Choose the implementation in `cli`, the composition root, and update the layer table and the boundary test together.

### Add a workflow

A workflow such as `project` or `planrun` builds on the task model: it creates tasks through the runner's public API and reads their state. It may import data packages, `harness` and `herdr`, never runner internals.

### Add a command

Commands live in `internal/cli`, one file per command or group, registered in `root.go`. A command wires concrete clients into the core and prints the result; behaviour belongs in the core or a workflow, where it can be tested without the CLI.

## Testing conventions

- Agent screens and hook payloads are captured from live runs and kept under `internal/harness/testdata`. Tests read them as they are; a new agent version gets new captures rather than edited ones.
- Runner tests use the fake herdr in `internal/runner/runner_test.go`, which records every call and answers from per-command handlers.
- The lifecycle rules a test may assert with `runner.CheckInvariants` are listed in the [state model](state-model.md).
- Live checks against real agents use a scratch build (`go build -o <scratch>/hrk ./cmd/hrk`) with `HRK_STATE_DIR` and `XDG_CONFIG_HOME` pointed at scratch folders, so the user's task store and `config.yaml` are never read or written. Set `HRK_TELEGRAM=off` too: runner panes get herdr's environment, not the scratch `XDG_CONFIG_HOME`, so a scratch runner reads the user's real config, and only this variable, which the kit passes on to every runner, keeps its news off the user's bot.

## Developing against a running install

The installed kit may be running the user's main session and runners while you work. Keep it untouched:

- Work on a branch in its own worktree; leave the main checkout on `main`.
- Never install a branch build: no `go install`, no `install.sh`, no copy into `~/.local/bin`, and no `hrk setup` or `hrk upgrade` run from it.
- Never point a branch build at the real state folder or config; use scratch `HRK_STATE_DIR` and `XDG_CONFIG_HOME`, with `HRK_TELEGRAM=off`.
- A config that names something the installed version does not know stops every `hrk` command, so add it to the real config only after upgrading.
