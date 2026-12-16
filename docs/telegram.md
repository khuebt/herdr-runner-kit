# Telegram

herdr-runner-kit sends runner news to your Telegram chat. Sending works with every main harness. Replies reach a Claude Code main session through its channel plugin, which routes them to the runner that asked. Pi/omp mains support outgoing news only: incoming replies are deferred, and these mains load neither the Claude plugin nor another poller. Answer in the pi/omp main chat instead, even when an outgoing message includes Telegram reply instructions.

## How it works

- **Sending:** when a task reports `needs-human`, fails, stalls, is held, ends turns without reporting, finishes, or a chain stops before its end, a detached process calls the Bot API `sendMessage`. `report` and `wait` never wait for the network. Transient transport failures (connection reset, EOF or deadline) get at most 3 attempts per chat, with 1-second then 2-second backoff and a 10-second timeout per attempt. A 2xx response whose body cannot be read or decoded counts as sent and is never retried. A chat already sent successfully is not resent because another chat failed. The final outcome is `notified` or `notify-failed`, with `notifyAttempts` counting HTTP attempts across chats and the original attempt tag retained. A timeout or lost response can mean Telegram accepted the message, so retry may deliver duplicates. `notified` confirms Telegram delivery only; main-session news uses its own owner routing.
- **Replying (Claude only):** the main session runs the official Telegram channel plugin, which owns the bot's update polling. When your reply arrives there, the main agent passes it to `hrk answer --from-telegram`. The kit never polls Telegram itself, and runners have `TELEGRAM_BOT_TOKEN` cleared so they never take over the bot.

## Credentials

The token and chat ids are read when a message is sent. They are never copied into the kit's config or state, and they never appear in events or errors.

Either point the kit at a dotenv file that holds `TELEGRAM_BOT_TOKEN` and `TELEGRAM_CHAT_ID`:

```yaml
telegram:
  envFile: ~/path/to/.env.local
```

or let it use the channel plugin's own files: the token from `<dir>/.env` and the chats from `allowFrom` in `<dir>/access.json`, where `<dir>` is `telegram.stateDir`, else `$TELEGRAM_STATE_DIR`, else `${CLAUDE_CONFIG_DIR:-~/.claude}/channels/telegram`. `telegram.chatId` overrides the chat ids from either source. Without credentials, Telegram is simply off.

`HRK_TELEGRAM=off` turns Telegram off whatever the config, the plugin folder or `$TELEGRAM_STATE_DIR` say. The kit passes it on to every runner it launches, so their news and the commands they start stay off too. A live check on a scratch state sets it.

Use the same bot for the plugin and the kit.

## Setting up the plugin

This setup is for a Claude main. Pi/omp outgoing notifications use the same kit credential resolver above and require no Claude installation when `telegram.envFile` is configured. The kit does not pass its resolved bot token into pi/omp.

Install the plugin in the Claude config folder of your main session, then disable it, so only the main session loads it:

```sh
CLAUDE_CONFIG_DIR=~/.claude2 claude plugin install telegram@claude-plugins-official
CLAUDE_CONFIG_DIR=~/.claude2 claude plugin disable telegram@claude-plugins-official
hrk setup --claude-config ~/.claude2
```

- The plugin's server needs [Bun](https://bun.sh).
- `setup` writes the plugin's `access.json` with your chat on an `allowlist`, so there is no pairing step. It never changes an existing access list.
- With a dotenv file (`telegram.envFile`), the plugin does not need its own `.env`. `main --exec` passes the token to the main session only.
- `main` enables the plugin for its own session with `--settings`. Every other Claude session leaves it off, so none of them takes over the bot's update polling. If the plugin has its own `.env` and is enabled everywhere, any session that starts it takes over the polling, and `doctor` warns about it.
- Channels can be turned off by an organization's managed settings. Claude then prints `--channels blocked by org policy` at start, and Telegram replies are dropped. Use a config folder whose account allows channels.

## Messages

Every message starts with the task's tag:

```
#t3 needs a decision · fix login
Drop the v1 endpoint? (recommended: yes)
Reply: #t3 <answer>
```

From a runner's second attempt on (see [commands.md](commands.md#context-handoff)), the tag names the attempt, such as `#t3a2 needs a decision`, and the reply repeats it.

A round of questions arrives as `#t4 needs 2 decisions`, one numbered line per question and `Reply: #t4 1<option> 2<option>, such as 1a 2b`. A `done` lists the runner's own decisions as `Decided:` lines above the summary.

`telegram.notify` selects the events (default: all of `needs-human`, `failed`, `stalled`, `held`, `turn-ended-unreported`, `usage-limit`, `api-error` and `done`). A `stalled` message quotes the prompt the runner is blocked on.

A `done` is held back only when all of these hold, so a chain sends one message at its end:

- it ends the task's first round: no `done`, `send` or `answer` came before it, so a `done` after `send` or `answer` is always sent;
- it settles no decisions; a `done` with `Decided:` lines is always sent;
- a task that waits on it is still `queued` or `held`; once its dependents run, it is sent.

A held-back `done` is recorded as a `notify-deferred` event. When a task later in the chain fails or is stopped, and so never reports the chain's end, the held-back dones before it go out in one message: `#t50 stopped; the chain before it finished: #t45 <title>: <summary>; #t46 …`, each summary cut to 200 characters. This needs `done` in `telegram.notify`.

## Replying

- `#t3 <text>` goes to t3: as the answer to its question, as a new message if it is running, or as the go-ahead for a held task.
- `#t3a2 <text>` goes to t3 while it is on attempt 2. A reply tagged with another attempt, such as `#t3a1` once attempt 2 runs, is refused, and the main agent asks you again. `#t3` always reaches the current attempt, also when you reply late to a question of the first attempt.
- Without a tag, the text goes to the only task waiting for you. With several waiting, the main agent asks which one you mean.
- For a held task, `ok`, `yes` or `duyệt` starts it; any other text starts it with that text as a note. A task held with `spawn --reason`, such as one waiting for a dependency, starts only on a reply tagged with its id.
- `approve spec <name>` or `approve pack <name>` never releases or answers a runner. The main agent confirms with you and records the approval with `project approve`.
- `status?`, `list` and `?` are for the main agent, which answers them itself.
- `status <name>` for a registered project asks the main agent for `project status <name>`. While a task is waiting for you, the text could also be its answer, so the main agent asks which you meant; `#t3 status <name>` sends it to t3.

## Starting the main session

These commands start a Claude main with incoming Telegram support. For pi/omp launch and explicit resume, see [setup](setup.md#pi-and-omp-main-sessions).

```sh
hrk main          # prints the command
hrk main --exec   # starts it, with the bot token from the kit's config
CLAUDE_CONFIG_DIR=~/.claude2 hrk main --exec   # with the plugin in another config folder
```

The skill and the plugin come from the Claude config folder the main starts in: `--claude-config`, else on `--resume` the folder the session's recorded transcript is in, else `$CLAUDE_CONFIG_DIR`, or `~/.claude`. So a resumed main gets the bot token of its own folder, unless an earlier source sets it. The token `--exec` passes keeps this order: a `TELEGRAM_BOT_TOKEN` already in the environment is passed on unchanged; else `telegram.envFile`; else the plugin folder `telegram.stateDir`, else `$TELEGRAM_STATE_DIR`, else the selected config folder's `channels/telegram`. Only that last step follows the selected folder. `main` warns when that folder has no skill. It starts Claude with the Telegram channel and sets the launch PID, folder owner and known session ID for [main-session verification](setup.md#the-auto-re-arm-hook). The skill in the system prompt keeps the routing rules in force for the whole session, including after compaction.

Run one such session per bot. It answers tasks from every repository. A reply sent while no main session is running is lost; send it again once the session is up.
