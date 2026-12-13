# herdr-runner-kit

Talk to one main agent and let runners do the work.

herdr-runner-kit keeps your main chat for conversation and coordination, using Claude Code by default or pi or omp with `main --agent`. It runs every coding, research and report task as a separate Claude Code, Codex, pi or omp **runner** in its own [herdr](https://herdr.dev) tab, with or without a git worktree. Runners record reports as events for the main agent; pi/omp deliver them when the interactive input gate is safe. When one needs a decision, you can answer from the main chat, or from Telegram when the main session uses Claude.

> **Status:** 0.x. A minor release may change commands or file formats before 1.0; `upgrade` asks before installing one. See [versioning](docs/versioning.md).

## How it works

- **The main agent answers directly** for ordinary questions, explanations and quick lookups.
- **Everything else becomes a runner:** code changes of any size, research, analysis reports, and skill or multi-step flows. The main agent first replies with a short brief (goal, approach, checks, kind and branch) and starts the runner when you agree, so you can add what is missing.
- **Each runner is visible.** It is an interactive agent in a herdr tab, so you can watch it or type into it.
- **Results arrive as events.** A runner calls `hrk report`, and the main agent's background `wait` wakes at once for news it has to act on; quiet news, such as a chain step's `done`, comes with the next wake or your next message. Tasks chained with `--after` start automatically when their parent is done.
- **Plans run phase by phase.** `plan run` gives each phase of an AgentKit plan a fresh runner on one shared branch, runs independent phases side by side, checks each finished phase against the files it declared, and resumes after a failure without redoing done phases. With `review: required` in `plan.md`, an independent read-only review runner on another harness checks the work, and the next phase fixes its verified findings.
- **Decisions never stall a runner.** A runner that needs input stays alive in its session, and your answer resumes it in the same context.
- **Projects keep their own record.** `new` starts a git repository with a project record and a herdr workspace, and `project status` shows where it stands. A project's runners open in its workspace and report to the main session working in it, or one started with `hrk main --project <name>`.
- **Discovery stops at your gates.** `project run` starts each discovery stage, from the brief to a stakeholder approval pack. Later stages wait until you approve the spec, the pack's outcome is recorded as yours, and later changes go through change requests you decide.
- **Milestones end in your merge.** After the pack, `project milestone start` plans each milestone and `chain` runs its features, integration and a close runner that prepares `release/<M>`. You merge that branch through a pull request; `milestone done` sees the merge and tags it locally. `project graduate` later moves the discovery folder out of the tree. The kit never merges into the default branch or pushes.
- **Usage limits need not stop a runner.** With a [`quotaFallback`](docs/config.md#keys) list, a runner whose agent hits its usage limit continues on the next agent in the same tab and checkout.
- **Long runners get a fresh context once.** When a runner's agent nears its context limit, it writes a handoff and the same task continues in a fresh session in the same tab and checkout. See [context handoff](docs/commands.md#context-handoff).

## Requirements

- [herdr](https://herdr.dev), with its server running
- [Claude Code](https://claude.com/claude-code) for the default main session and Claude runners; not required for a pi/omp main
- [Codex](https://github.com/openai/codex) for Codex runners (optional)
- [pi](https://github.com/earendil-works/pi) or [omp](https://github.com/can1357/oh-my-pi) (oh-my-pi) for pi and omp main sessions or runners (optional), each with its herdr integration: `herdr integration install pi`, `herdr integration install omp`. A pi or omp runner spec must name its model; main sessions may use runtime defaults. For an explicit model, use `pi:openai-codex/gpt-6-luna:high`; see [agent spec](docs/config.md#agent-spec)
- git, for worktree runners

## Install

On Linux or macOS (amd64 or arm64):

```sh
curl -fsSL https://raw.githubusercontent.com/khuebt/herdr-runner-kit/main/install.sh | sh
```

It verifies the download, installs the `hrk` command to `~/.local/bin` (with `herdr-runner-kit` kept as an alias) and runs `setup`. `hrk upgrade` installs newer releases. See [installation](docs/installation.md) and [upgrading](docs/upgrading.md).

To build from source:

```sh
go install github.com/khuebt/herdr-runner-kit/cmd/hrk@latest
```

## Get started

```sh
hrk setup     # skill, auto re-arm hook, config and state
hrk doctor    # checks herdr, the agents and Telegram, and prints fixes
hrk main --exec                  # Claude (default)
hrk main --agent pi --exec       # pi runtime default model
hrk main --agent omp --exec      # omp runtime default model
hrk main --agent pi:openai-codex/gpt-6-luna:high --exec
```

`main --exec` loads the routing rules and news delivery for the selected harness. Authenticate and complete setup in that runtime first; pi/omp mains require interactive terminal input and output and keep normal approval prompts. Their extension, prompt and references are managed by the kit without Claude setup. Run inside herdr so runners open as tabs next to the main session. After a reboot, exit any restored agent and explicitly resume with the same `--agent` spec, for example `hrk main --agent pi --exec --resume`; see [setup and recovery](docs/setup.md#pi-and-omp-main-sessions). Automatic herdr restore of the extension is not guaranteed.

Pi/omp news delivery confirms a durable transcript entry, not that the model read or acted on it. Their main-session usage is `not supported`, and Telegram is outgoing-only. See [main-session commands](docs/commands.md#main-launch-and-delivery).

Then talk to it as usual:

| You say | What happens |
|---|---|
| "What does `wait` do?" | the main agent answers |
| "Fix the typo in README" | a `fix` runner |
| "Compare fsnotify and polling and write it up" | a `research` runner |
| "Plan the auth feature, then build it on Codex after I approve" | a plan runner, then a code runner held for your approval |
| "Run the auth plan" | the main agent shows the waves from `plan run --dry-run`, then runs `plan run` when you agree |
| "Start a new project from this idea" | the main agent asks for the folder and remote, then runs `new` |
| "Where are we on demo-app?" | the main agent runs `project status demo-app` |
| "The spec looks good, approve it" | the main agent records it with `project approve spec --by <you>` |
| "I merged the M1 release" | the main agent runs `project milestone done M1` and relays the local tag |

## Kinds

Each runner has a kind, which picks its default agent and whether it gets its own git worktree.

| Kind | Default agent | Worktree | Use for |
|---|---|---|---|
| `code` | Claude Sonnet, medium effort | yes | features and refactors |
| `flow` | Claude Opus, high effort | yes | skill flows that change code, such as `--skill ak:cook` |
| `fix` | Claude Sonnet, medium effort | no | small fixes and edits |
| `research` | Claude Sonnet, medium effort | no | investigation and analysis |
| `report` | Claude Sonnet, medium effort | no | written reports and reviews |

Ask for another agent, model or effort in your own words, or change the defaults in the [configuration](docs/config.md). Finished runners close on their own 30 minutes after they finish. One you ask the main agent to `keep` stays open for 4 hours after it finished (`keepFor` in the [configuration](docs/config.md)), and the kit tells you about any process a closed runner left running. Their worktrees and branches stay until `cleanup` removes them; once a branch is merged, the main agent offers to do that, and waits for your yes.

## Telegram

With a bot configured, the kit sends runner news (questions, failures, held tasks, finished chains) to your Telegram chat, and your replies reach the runner that asked: `#t3 use option A`, or just the answer when only one task is waiting. Sending works independently of the main harness. Pi/omp mains do not receive Telegram replies. Replies need a Claude main session to load the Telegram channel plugin, which some organization policies block. See [Telegram](docs/telegram.md).

## Documentation

- [Installation](docs/installation.md)
- [Upgrading](docs/upgrading.md)
- [Setup, doctor and uninstall](docs/setup.md)
- [Commands](docs/commands.md)
- [Report contract](docs/report-contract.md)
- [Configuration](docs/config.md)
- [Telegram](docs/telegram.md)
- [Versioning and releases](docs/versioning.md)
- [Architecture](docs/architecture.md), for contributors
- [Contributing](CONTRIBUTING.md)

## License

[MIT](LICENSE)
