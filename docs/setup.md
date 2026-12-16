# Setup, doctor and uninstall

## setup

`setup` installs the Claude main integration described below. Pi/omp mains materialize their own runtime assets at launch and need no Claude installation or skill setup; see [Pi and omp main sessions](#pi-and-omp-main-sessions).

```sh
hrk setup
hrk setup --claude-config ~/.claude --claude-config ~/.claude2
```

`setup` makes the machine ready and prints each change. A second run prints `no changes`. It:

- writes `~/.config/herdr-runner-kit/config.yaml` with only `schemaVersion` when there is no config yet;
- creates the state folder;
- when the binary still has its old name `herdr-runner-kit`, as after an upgrade from before the rename, adds an `hrk` link beside the `herdr-runner-kit` on your `PATH`;
- installs the main-agent skill into `<claude config>/skills/herdr-runner-kit/` (`SKILL.md` and `references/commands.md`);
- adds the auto re-arm Stop hook, the prompt news `UserPromptSubmit` hook and the `/clear` `SessionStart` hook to `<claude config>/settings.json`;
- when Telegram credentials are configured, writes the Telegram plugin's `channels/telegram/access.json` with your chat on an allowlist, if the plugin has no access list yet.

`--claude-config` selects the Claude config folders, and can be repeated. Without it, setup uses `$CLAUDE_CONFIG_DIR`, else `~/.claude`.

### Skill files and your edits

Each installed file carries a marker line with the version that wrote it and a hash of its content. `setup` replaces a file only while that hash still matches. If you edited a file, setup leaves it as is, shows the difference and exits with an error. `--force` replaces it.

### The auto re-arm hook

`setup` installs a Claude Code `Stop` hook with `asyncRewake`. After each main-agent turn it watches for actionable news in the background. The hook requests a wake with the news lines, quiet lines first. The receiving turn fetches the lines with `hrk wait --all-news --timeout=2s` in the foreground. The hook offers each line once. It ends the wake message with `(offer N)` and keeps a mark of that offer; the next hook looks for that text in the transcript of its own session, after the position recorded then. If Claude took the wake in but answered without fetching, the news stays pending for the next `hrk wait` or the next new news, and later turn ends do not offer it again. A wake that is only queued also shows in the transcript, so the prompt news hook, when it moves the cursor past offered news for the quiet lines after it, prints that offered news again, each actionable line marked `needs action:` (quiet lines repeat unmarked), and its `woke` event names those tasks too. You may see such a line twice; it is never dropped. If the transcript does not show the wake, it is offered again. Only a fetch, or that prompt delivery, moves the cursor, so pending news is never lost. The hook retains quiet news across its 30-minute re-arms and uses the usual 50-minute inactivity deadline. See [What `wait` reports](commands.md#what-wait-reports).

Use `hrk main --exec` in its own terminal pane for idle wake-ups. Claude Code background jobs are outside the supported setup for idle wakes. They can report news to an interactive main. To bring a recorded background conversation back as an interactive main, resume it in its own pane with `hrk main --exec --resume <session-id>`.

When `~/.agentkit/trust.json` pins Claude and the `claude` binary on `PATH` no longer matches that pin, for example after Claude Code updated itself, `hrk main --exec` prints a warning that names the pinned and running versions and the command `ak secrets trust claude --refresh`. It only warns: it never edits the trust file, and re-pinning needs a normal terminal. Without a trust file or a Claude pin it prints nothing, and it stays silent when `claude` is a script, because `ak` then pins the interpreter. To save time it hashes the binary only when the file is newer than the pin or its path differs from the pinned one. `hrk doctor` shows the same check as an `ak secrets pin` line when a pin exists.

One hook per main serves it: it alone offers news and closes finished runners, and holds a lease, a lock the kernel frees when the process ends, while it runs. The hook of each new turn end takes the lease over: it asks the hook holding it to exit with `SIGUSR2`, after checking that the process's command line ends in `__autoarm`, and waits for the lock however long that hook takes to answer. That hook stops, also in the middle of closing a runner, and lets the lock go; it exits as `handed-over` once another hook holds the lock, and serves again if none takes it within a second, because the hook that asked died or gave up. If it dies instead, the kernel frees the lock. A hook that cannot ask the holder, because the holder is not a Stop hook, exits as `locked` and leaves it serving; if the holder is already gone, it waits until the kernel frees the lock, which can take some milliseconds after the process has exited, and takes it. If another hook woke the main before the new one took over, the new one exits as `wake-pending`, so the cursor stays free for the fetch the wake asks for; the turn the wake starts ends in a hook of its own. The lease is `cursor-<owner>-lease.lock`, which Stop hooks from before this lease never take, so after an upgrade an old hook keeps only its own idle lock and does not block new ones. A new hook that finds an old hook holding the cursor waits for it, and exits as `wake-pending` if that hook woke the main meanwhile. While another `hrk wait` or the prompt news hook holds the cursor, the serving hook keeps the lease and looks again every 5 seconds. When nothing is running, the hook exits unless a finished runner of the session is still open. In that case it stays to close the runner on the same schedule as `gc`. While it waits it checks the event log every 5 seconds, so news of a runner started outside the main's turns, such as from a plain shell or with `spawn --owner`, still wakes the idle main within seconds. Runners that finish while no main session is running stay open until the next `gc`.

- Both `main --exec` and the command printed by `main` set `HRK_MAIN` to the launch process's PID. The Stop hook checks that it runs under that process and, when the launch selected a Claude session ID, that the hook payload has that ID, or a session ID that [the /clear hook](#the-clear-hook) linked to it. Only a verified launch can use `HRK_MAIN_OWNER` to keep owner routing stable across directory changes. Runners, whose `HRK_TASK` is set, skip the hook. If verification fails, the hook exits quietly before reading news, moving its cursor or re-arming. A `wait` using an owner's default cursor also exits quietly when its inherited main claim fails verification.
- The hook records the verified session ID and owner on every turn. The `main-sessions` file in the state folder keeps the newest 4 sessions of each Claude project folder and owner and 64 in all. A compacted or resumed main can use its recorded ID and owner if the launch environment is missing or the old launch process has exited. `hrk main --exec` lists its session ID and owner before it starts Claude; a resume keeps the owner already recorded for the session. A main that Claude moved to the background as a job is recognised from Claude's own session files and registered under the job's new session ID with the same owner, and the link keeps it a main after the original exits. A job whose original exited before any hook served it is not recognised: restart the main with `hrk main --exec --resume`, which `spawn` and `doctor` say in their warning. [Architecture](architecture.md) has the evidence and why the job's `HRK_MAIN*` variables are not trusted.
- A session herdr restores after a reboot still lacks the Telegram channel and the routing rules, which `main --exec` passes. Exit it and run `hrk main --exec --resume` in the same pane. This resumes the session herdr recorded for that pane, or the current folder's newest recorded session. You can also pass a session ID explicitly, and `hrk main --resume` prints the command. Claude runs under the config folder the session's recorded transcript is in, such as `~/.claude2`, so `CLAUDE_CONFIG_DIR` need not be set for it: it is set to that folder, also in the printed command, and unset for `~/.claude` (told apart by file identity, so a linked home counts), where Claude keeps its default account. A different `CLAUDE_CONFIG_DIR` in the shell is not refused: it is replaced, with a note naming both. Only a `--claude-config` that names another folder is refused. When the recorded transcript is gone, the shell's value is kept. The Telegram bot token comes from that folder's plugin only when no inherited `TELEGRAM_BOT_TOKEN`, `telegram.envFile`, `telegram.stateDir` or `$TELEGRAM_STATE_DIR` sets it first; see [telegram.md](telegram.md). `hrk main list` shows every main of the repository with its label, config folder, state (`registered` when the kit knows it and its transcript is there or, before its first turn, not recorded yet; its config folder shows after that turn; `stale` when the transcript is gone; it does not tell whether the main is open in some terminal, which `hrk doctor` run in a pane tells for that pane's main) and the command that resumes it; `--all` shows every repository's. `/clear` keeps news arriving through [the /clear hook](#the-clear-hook).
- The hook stops when the verified launch process exits or Claude stops the hook's shell, releasing the cursor for the next wait. For a restored session, the hook watches the parent of its shell as the Claude process.
- It names the binary by absolute path, and does nothing when that binary is gone. Run `setup` again after moving the binary.
- Claude wakes the agent when a hook exits with 2, which is also how a crashed Go program exits. So `__autoarm` exits with 3 on news, and the hook turns only that into 2. A crash never wakes the agent.
- `hrk events` records each hook exit as `autoarm-exit` while the event log is writable. `wake-requested` (or `wake-requested-background`) records the handoff to Claude. The foreground `hrk wait` records `woke` after it prints the news and saves the cursor. `notified` records the Telegram notification.
- Every other key and hook in `settings.json` stays in place. `--no-hook` removes the kit's three hooks. Setup does not lock `settings.json`, so avoid running it while another tool edits that file.

### The prompt news hook

`setup` also installs a Claude Code `UserPromptSubmit` hook. When you send the main session a message while quiet news waits for it, the hook prints those lines and Claude adds them to your message, so they arrive without an extra wake. It leaves the news alone when there is none, when any news that wakes the main session is also pending and was not offered yet (the wake brings the quiet lines with it), under `wakeOn: all`, and when another `hrk wait` holds the cursor. Pi and omp mains are unaffected; their extension delivers news.

- It serves only the main session it runs in, with the checks of the Stop hook: a runner (`HRK_TASK` set), another Claude session and a pi/omp main are skipped before any news is read.
- It moves the main cursor past the lines only after it printed them, so a line is delivered once, by this hook or by the next wake, never both. The one repeat is news the Stop hook already offered in a wake that may only have been queued: this hook prints it again with the quiet lines after it, marked `needs action:`, before the cursor passes it. Claude runs every `UserPromptSubmit` hook for a message, and drops the context all of them added if another hook blocks the message. The lines are then lost to the main session, because the kit does not check that a turn received them; they stay in `hrk events`. Delivery through the Stop hook's wake does not have this limit.
- The auto re-arm hook keeps quiet news in memory while it waits. If it holds the cursor, the prompt hook asks it to yield with `SIGUSR1`, after checking that the process's command line ends in `__autoarm`. The Stop hook drops what it held, pauses half a second, and waits on from the cursor the prompt hook leaves, so it stays a waiter even if the turn your message starts is interrupted or ends in an API error, which run no Stop hook. A hook from an older install ignores the signal, so the prompt hook waits its 3 seconds, delivers nothing, and leaves the lines to that hook's wake until it ends.
- A delivery is recorded as a `woke` event naming the tasks, including those of an offered line it repeats, as a wake is, so `hrk events --task` and the report-to-wake timing show it.
- It never blocks your message: every error ends in exit status 0. It delays the message at most about 3 seconds, the time it waits for the cursor.

### The /clear hook

`setup` also installs a Claude Code `SessionStart` hook with the matcher `clear`. `/clear` (or `/new`) starts a new conversation with a new session id in the same Claude process, while the environment still names the old one in `HRK_MAIN_SESSION_ID`. Without the hook, every launch check refuses the new id: the Stop and prompt news hooks skip the session, `hrk wait` returns nothing, and `hrk spawn` warns that the session is no registered main.

- The hook (`hrk __mainclear`) records the new session id as the same main, with the owner of the launch session, so the owner's news cursor and attached projects follow it. It links the new id to the launch id in `main-parked`, the file a parked main uses, and the launch checks accept a session linked to `HRK_MAIN_SESSION_ID`. The newest session linked to each main stays in `main-sessions` however many other mains of its folder start. A second `/clear` links to the launch id again.
- Only the Claude process `hrk main` launched may re-bind: the hook needs `source` `clear`, a launch session id, no `HRK_TASK`, a Claude main, and `HRK_MAIN` naming the Claude process that runs the hook itself, not merely an ancestor. A runner, a Claude started from the main's shell and any other session are left alone.
- It never blocks the new conversation: every outcome ends in exit status 0.
- `/clear` is not handled in a main that Claude parked as a background job, nor in a main herdr restored without the launch environment: there, run `hrk main --exec --resume` after a `/clear`.

### A second main in the same repository

`hrk main --exec --name <label>` starts another main in the same repository, such as one for reviews beside the one for features. Each gets only the news of the runners it spawned, and a labelled main gets project news only for the projects attached with `--project`. A labelled Claude main starts without the Telegram channel, because one bot allows one poller: add `--telegram` to the one main that should take Telegram replies, and leave the channel off in the others. A label whose main, started with `--exec`, still runs is refused. `hrk main --exec --resume` keeps the label. See [Several mains in one repository](commands.md#several-mains-in-one-repository).

## Pi and omp main sessions

Install and authenticate the selected runtime, complete its own setup, and install its herdr integration (`herdr integration install pi` or `herdr integration install omp`). Start from the project folder in an interactive herdr terminal:

```sh
hrk main --agent pi --exec
hrk main --agent omp --exec
hrk main --agent omp:openai-codex/gpt-6-luna:high --exec
```

Terminal stdin and stdout are required. Main sessions retain normal trust/approval prompts; runner auto-approval flags and input locks do not apply. The kit loads a private, content-versioned extension, prompt and command references from `main-runtime/` in the [state directory](config.md#state). New transcripts start under `main-transcripts/`, and `main-sessions.json` records the real session file. Do not install the extension globally or edit these generated assets. Launch and resume recreate the required assets without Claude setup.

News waits until the TUI can prove it is idle with an empty, focused editor, no queued input, paste or modal. RPC/headless mode does not deliver news. If setup or a modal prevents observation, delivery stays paused; finish setup or dismiss the dialog. On Omp, opening and dismissing `/settings` can re-establish observation after startup/resume. Follow [news recovery](commands.md#pi-and-omp-news-recovery) when a lifecycle operation lacks a completion signal.

### Explicit recovery after a reboot

Exit any agent herdr restored in the pane first, then return to the same owner and working directory and run the matching command:

```sh
hrk main --agent pi --exec --resume
hrk main --agent omp --exec --resume
hrk main --agent pi:openai-codex/gpt-6-luna:high --exec --resume <session-id-or-file>
```

Without a reference, resume tries matching herdr pane metadata, then the newest registered session for that harness, owner and canonical cwd. An explicit reference must be a registered ID or file for that same identity; unknown, ambiguous, missing or mismatched transcripts are refused. When recovering pending news, select its original session if the newest registration is different. Do not delete pending state or transcripts to bypass an error.

Repeat an explicit model/effort spec on resume; bare `pi`/`omp` selects current runtime defaults. Resuming through the runtime CLI directly can omit the kit's extension, prompt, references and environment. Automatic herdr restore is not verified to retain them, and the kit does not register a replacement restore command. The supported recovery path is explicit `hrk main ... --exec --resume`. Process-restart checks do not establish physical power-loss guarantees.

## doctor

```sh
hrk doctor [--claude-config DIR]…
```

`doctor` changes nothing. It prints `ok`, `warn` or `fail` for each check, with the fix for each problem, and exits 1 when a check fails:

- the binary on `PATH` is this one, the config loads, and the state schema is not newer than the binary;
- herdr is installed and its server is running;
- herdr's Claude, Codex, pi and omp integrations are current;
- `claude`, `codex`, `pi`, `omp` and `git` are installed, the flags the kit passes still appear in their `--help`; the `ok` line shows the version;
- pi and omp are optional: a missing binary or herdr integration is a `warn` that says "(not used by your config)", and a `fail` only when a kind or a `quotaFallback` entry in your config names that harness;
- the runner memory cap (Linux only, see [config.md](config.md#runner-memory-cap)): a short-lived process can be moved into a systemd scope capped at `runnerMemoryMax` through `busctl --user`, as each runner's agent is; the `ok` line shows the cap. On Linux where that fails it is a `warn` with the reason, since runners then share herdr's memory; it never fails. On macOS, or with `runnerMemoryMax: off`, it is `ok` and says why there is no cap;
- herdr's oomd preference (Linux only): the kit finds the herdr server that owns the socket `herdr status server` names, and the systemd unit its cgroup belongs to. When that `.service` has no `ManagedOOMPreference=avoid` (or `omit`), it is a `warn`, since under memory pressure systemd-oomd may kill herdr and every session in it. The fix is a drop-in the user applies: `systemctl --user edit herdr.service`, add `[Service]` and `ManagedOOMPreference=avoid`, then `systemctl --user daemon-reload`; it takes effect at the next herdr restart. The kit never edits the unit. When herdr does not run as a service it is `ok`; a failed lookup is a `warn` with the reason, never a `fail`;
- Telegram credentials are found;
- for each Claude config folder:
  - the skill is installed by this version, and unedited;
  - the auto re-arm hook points at this binary;
  - the prompt news hook is installed and points at this binary (a `warn` when missing);
  - the `/clear` hook is installed and points at this binary (a `warn` when missing);
  - herdr's state hook is registered in `settings.json`, not just present as a script;
  - the `--dangerously-skip-permissions` prompt has been accepted;
  - the Telegram plugin is installed, has an access list, and loads only in the main session (see [telegram.md](telegram.md));
- Claude trust per config folder that runners use, including folders recorded by earlier Claude tasks: Claude has run with it, so its `.claude.json` exists, and whether the current repository is already trusted there (information only; the kit marks each runner's folder trusted at launch).

## uninstall

```sh
hrk uninstall [--claude-config DIR]…
hrk uninstall --purge
```

`uninstall` removes the skill files that still match what setup wrote, and the auto re-arm, prompt news and `/clear` hooks. Files you edited are kept and listed. `--purge` also deletes the kit's config folder and state folder after you confirm; `--yes` skips the question. The `hrk` binary, its `herdr-runner-kit` alias and the Telegram plugin's files are left in place.
