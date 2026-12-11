# herdr-runner-kit commands

Every command prints short plain text. `hrk <command> --help` lists every flag.

## Tasks

| Command | Use |
|---|---|
| `spawn [flags] --stdin` | Record a task and open its runner. Returns at once. |
| `list [--all]` | Your tasks and every registered project's, with stored status, herdr's live state, TAB (`open` with when `gc` closes it, `kept until HH:MM`, `kept`, `closed` or `-`), AGE and LAST, the age of the latest event. `--all` shows every owner. |
| `show <id> [--prompt]` | One task as compact text: status, times, tab, `usage:` of a Claude runner, worktree, `git:` line, summary, decisions, question, outputs, last 5 events. The prompt only with `--prompt`. |
| `show <id> --json [--events N]` | The task as one JSON object, or `{task, events}` with `--events`. Parse this, never the text view. |
| `peek <id> [--lines N]` | The runner's visible screen (default 30 lines), secrets hidden. Use it instead of `herdr pane read`. |
| `send <id> --stdin` | Type a new prompt into a live runner. A done or failed task runs again; a stopped one, one whose worktree was cleaned up, or one still starting or showing a startup dialog, refuses: send again once it started. |
| `answer <id> --stdin` | Answer a `needs-human` question. The id may name an attempt, such as `t3a2`; one for an attempt that ended is refused. |
| `answer --from-telegram --stdin` | Route a Telegram reply by its `#id` tag. |
| `release <id> [--note TEXT]` | Start a `held` task. |
| `focus <id>` | Switch herdr to the runner's tab. |
| `stop <id>... [--remove-worktree]` | Quit runners and close their tabs, several ids in one call. Branches are always kept. A main-checkout task gets a note naming untracked files it may have left. |
| `gc [--kept]` | Close runners of tasks that finished 30 minutes ago or more, and kept ones past the config's `keepFor` (4h). `--kept` also closes kept runners past `--older-than`. |
| `keep <id> [--off]` | Keep a finished runner's tab open for `keepFor` (4h by default) instead of letting `gc` close it after 30 minutes. `--off` lets `gc` close it again. |
| `cleanup [id]... [--yes]` | List finished worktrees and branches left behind, yours and every project's: merged (squash and rebase merges included), unmerged, dirty, or kept (a kept runner, or a branch a task that has not started yet will start from: `<id> starts from it`). `--yes` removes the merged ones. |
| `events [--since 1h] [--task ID] [--timings]` | The event log, or measured latencies. |
| `events --learning [--task ID] [--project NAME]` | Use it when the user asks how much steering tasks took. Per task: agents, attempts (starts plus reopening sends), nudges, sends, answers, agent switches, duration, ACTIVE (time in working rounds), STALLED, IDLE-KEPT (a kept tab open after the finish), time waited on a human after the spawn, and UNITS of token usage. |
| `usage [id...] [--since 24h] [--owner DIR \| --all] [--by task\|owner] [--main] [--json]` | Use it when the user asks what tasks or the main session cost in tokens. Per task: calls, MAX-CTX, subagents and UNITS (input 1, cache read 0.1, 5-minute cache write 1.25, 1-hour write 2, output 5; not money), and a total. Claude runners only; others show `-`. `--main` adds main sessions. |
| `heavy -- <command> [args...]` | Run your own tests, lint, typecheck and builds this way too: it waits for one of `heavySlots` slots (2 by default) shared with every runner, then runs the command and exits with its code. |
| `heavy [--json]` | Who holds each heavy slot and who waits, with command and age. Use it when a runner, or your own check, seems to wait. |
| `sync <id> [--from REF] [--no-send]` | Merge origin's default branch (such as `origin/main`), or REF, into a worktree task's branch and ask the runner to re-run its checks. Refuses a busy agent, background work, an agent herdr cannot check, or a dirty worktree, and fetches only after those checks; a conflict is aborted and the text to `send` is printed. When it suggests `--from main`, local main has commits origin lacks. |

## Main session's own work

Each of your calls re-reads your whole context, about 200k tokens in a long session; a light agent's call carries 30k to 60k. So keep reading out of it:
- A lookup is at most two commands, such as one search and one read. A longer one goes to the `scout` skill when it is installed, else an `Explore` subagent with `model: sonnet` briefed with paths, else a runner. Never fork your context for it: a fork carries all of it.
- Never poll runners with `list`, `show`, `events`, `herdr pane read`, the tasks folder or `sleep`; `wait` or the hook brings their news. Use `list` and `show` when the user asks for status.
- A runner's screen: `peek <id>` (text). Never a screenshot: an image stays in your context until the next compaction.
- In a Claude session `hrk main` started or resumed, the auto re-arm hook runs `wait` after every turn; a `wait` of your own beside it only gets `already waiting`. One exception: after `/clear` in a resumed main session the hook stops, so run your own `hrk wait` in the background there until you restart with `main --exec`.
- For Claude, after a reboot herdr restores the main session without Telegram and without these rules in the system prompt. Tell the user to exit it and run `hrk main --exec --resume` in the same pane; it resumes the session herdr recorded for that pane, else this folder's newest main session, or `--resume <id>` names one.

## Pi and omp main lifecycle

In a pi/omp main launched by the kit, the main-only extension owns one attached news child. Do not start `hrk wait`, install the extension globally, load the runner input gate, or change harness approval settings. `HRK_MAIN_OWNER` is fixed at launch; changing shell directories does not reroute news. Project attachments remain kit-owned and are read by the news child.

News stays pending until the interactive UI is ready, idle, has no queued prompts or modal, and its editor is completely empty, including whitespace. Input and paste activity postpone delivery by at least 500 ms. Retry and compaction also hold delivery. A status message is informational; never clear the user's draft or trigger a model turn to dismiss it. Finish setup or dismiss the modal yourself when the status asks. Unknown runtime UI state holds news instead of guessing. On omp, if an empty editor still shows pending news after startup/resume, open `/settings` and dismiss it to confirm the UI is ready. If a session switch or fork fails or is cancelled after the child closes, the status asks for `/reload` to reconnect on the original session.

Each `hrk-news` custom message carries a batch identity. A receipt means its exact entry is durable in the original session transcript, not that the model acted on it. Relay the news once. Do not retry an append, invent an ACK, delete the transcript, or start a competing waiter to fix a delayed receipt. `/new`, `/resume` and branch/fork must wait for unresolved news. After `/reload`, never-sent news is handed over and sent once; an attempted batch without a receipt stays pending for a late append or full exit and explicit resume. The extension never retries an uncertain append in the same live process. A missing/corrupt transcript or uncertain append needs recovery in that original session. Exit and explicitly resume when the extension asks; preserve the original file.

Use `hrk main --agent pi --exec --resume` or `hrk main --agent omp --exec --resume` after exiting the old main. The launcher restores the selected harness, session file, extension, prompt and references. Herdr reboot auto-restore is not a substitute. Main token usage for these harnesses is `not supported`, with JSON `null`. Outgoing Telegram notifications still work; incoming Telegram and Claude's `reply` tool/channel are unavailable in pi/omp. Route human answers from the main chat with `hrk answer` or `hrk send`.

## Projects

| Command | Use |
|---|---|
| `new <path> (--brief FILE \| --stdin) [--remote URL] [--reference REPO] [--name NAME] [--team solo\|small\|large] [--allow-non-empty]` | Start a project: a git repository with the git-ignored original brief, the project record, one first commit and a herdr workspace. Never pushes. |
| `project status [name]` | Where a project stands and the next step, with the process checklist. Reads the kit's record and tasks and the committed process standard. |
| `project register <path> [--name NAME] [--reference PATH] [--team solo\|small\|large]` | Register an existing git repository as a project. A committed record names its reference repository without a local path; `--reference PATH` gives it. |
| `project check [name]` | List what the process standard misses, required and recommended, and the files M0 still writes. Exits non-zero while a required item is missing. Also warns, without failing, about committed `handbook/` lines that name the kit, a runner task id or a home path. |
| `project process set [--project NAME] key=value...` | Record answers in `handbook/foundation/process.md` and commit that file alone. An empty value removes a key; a value that looks like a secret is refused. `jira.ticket.discovery=ABC-12` and `jira.epic.M<n>=ABC-40` put a ticket key, placed as `commit.format` says, into the kit's own commits: discovery ones (gates, `process set`, `graduate`, `handbook apply`, stage runners) and the milestone's plan, close and done ones. A runner learns its key when it is spawned, so record the epic before the plan runs; the scaffold, feature and integrate runners get no key, and so does a task spawned without a stage unless `spawn --ticket` gives it one. |
| `project team <solo\|small\|large> [--project NAME]` | Change the team size the checklist scales with. |
| `project handbook apply [name] [--dry-run]` | Opt a running project into the standard handbook layout: add the missing files and sections only, then record the opt-in. Run `--dry-run` first and show the user. |
| `project adopt <path> --team solo\|small\|large [--name NAME]` | Register a running repository (or reuse its registration) and spawn the read-only `adopt-audit` runner, which writes `audit.md` and `gaps.yaml` in its out folder and commits nothing. Prints the import command. Refused, before anything changes, on a live or graduated project, while an audit of the project runs, and for a separate repository inside a project's folder. |
| `project adopt decide [name\|--project NAME] (--import-gaps FILE \| --stdin \| --accept-recommended)` | `--import-gaps` (alone) records the audit's gaps in the project record, keeping decisions of unchanged gaps. `--stdin` takes one decision per line, `A1 keep\|move\|skip "<value>"`; a value goes through the checks of `process set`, and without one the recommended option records the audit's proposed value; an empty value on `keep` or `move` records nothing for the gap. `--accept-recommended` takes the recommended option for every undecided gap that is not for the user, refused while a gap for the user is undecided. On a live project, `--stdin --by NAME` corrects the value of a decided gap (same option, new value), committed at the next `request sync`; a value naming the kit, a task id or a home path warns. |
| `project adopt facts [name\|path] [--json] [--commits N]` | Fetches the base's remote first (a failed fetch warns), then read-only facts of a running repository for an audit: the `origin/<base>` commit it describes, default branch, branches by prefix, tags, ticket key share, merge style, docs at their usual paths, CI files, `package.json` scripts, migrations, whether `plans/` and `docs/` are ignored, and the names of tracked secret-looking files, never their contents. Works on an unregistered repository path too; spawns and writes nothing. |
| `project adopt apply [name\|--project NAME] [--dry-run] [--allow-stale-refs]` | Fetch the base's remote, record the decided gaps' values for process keys with `process set` (a `move` or `target:` value as `target: ...; not in place yet`, with a backlog item), then run `handbook apply`, which makes no duplicate of a layout file the audit named an equivalent of; each commits alone. Refused on a shared branch (`main`, `master`, `develop`, `release/*`, those `branch.protection`/`branch.model` name) or a detached HEAD (prints `git switch --no-track -c <branch> origin/<base>`), after a failed fetch without `--allow-stale-refs`, while a gap is undecided, and on a live project. A decided value replaces a different committed one, printed as `key: old -> new`. `--dry-run` prints the values, the handbook steps and why the real run would refuse (a busy checkout included), and changes nothing. |
| `project run adopt-docs\|adopt-baseline [--project NAME]` | Before finish, on the adoption branch: `adopt-docs` writes the reverse documentation (architecture, ADRs numbered after the existing ones with status "Accepted, ghi lại lúc adopt", risks, conventions linking to AGENTS.md, and `handbook/product/as-built.md`); `adopt-baseline` writes `handbook/product/adoption.md`. Both commit in the main checkout, so the second waits for the first; refused on a shared branch, on a live project, and after a failed fetch without `--allow-stale-refs`. The prompts name the `origin/<base>` commit and the merge base the branch builds on. |
| `project adopt stale [name]` | Name the sections of `handbook/product/as-built.md` whose evidence files changed since the commit that last changed it, and list cited files the repository lacks as missing evidence. Read-only; exits non-zero while a section is stale. Reads `Evidence:` lines and sub-lines (also `Bằng chứng:`) and the `Evidence` column of a table; cited lines such as `:52,238` or `#L10-L20` are dropped, and evidence naming no path is listed as `unread evidence`. Globs in evidence count; a document several sections cite (such as README) stales only the sections with no narrower evidence. When the changes came from merged pull requests it suggests `hrk project request <KEY> --project <name> --stdin` to refresh the description. |
| `project adopt finish [name\|--project NAME] [--allow-stale-refs]` | Fetch the base's remote, then make a registered, already-live repository a live project, adopted at the merge base of HEAD with `origin/<base>` (survives a squash): its gates pass; `project run` stages, `cr decide`, gate outcomes, milestone commands and `graduate` are refused; work arrives as requests (`project request`). Refused while HEAD holds no `handbook/product/adoption.md`, while the latest audit's gaps are not imported or a gap is undecided, the process standard misses a required item (checklist files count), a milestone is in progress, a runner of a refused stage is live, the checkout is on the base branch (`branch.base`, else `origin/HEAD`, else a local `main` or `master`) or a detached HEAD, or the base branch is unknown (record `branch.base`; an adoption never guesses it), the fetch failed without `--allow-stale-refs`, `adopted-at` or `built-on` is not the merge base with `origin/<base>`, a `review.paths` glob or `files.*` path matches no file, or one of the audit's quick `checks:` passes at the merge base and fails at HEAD. Planned milestones stay in the record and are not run. Commits the records on the current branch. A live project has no gate outcome or milestone, so its later record changes (`decide`, `backlog add`, `team`, `dep`, `cr decide`, `share`, `handbook apply`, `request set`) are committed by `project request sync` or `project release notes`, on a branch; run `adopt finish` again after a failed commit. Status warns while changes are pending. |
| `project request <KEY> (--brief FILE \| --stdin) [--title T] [--source S] [--class small\|medium\|large\|scope] [--from B<n>] [--initiative SLUG]` | Live projects only: take in a request by its ticket key (matching `jira.key` when recorded, new to the record). Keeps the original brief verbatim and git-ignored under `handbook/product/requests/original/<KEY>/`, never committed; records it as `intake`; starts the request runner, which drafts the card into its out folder, reports class, route and title, and commits nothing. `--title` and `--source` are committed, so secrets, emails and phone numbers are refused. `--from B<n>` takes up a backlog idea. `--class scope --initiative SLUG` is a change to that initiative's approved scope: it reopens its gate (refused for an initiative not approved yet). See **Requests on a live project** below. |
| `project request start <KEY> [--kind fix\|code] [--review\|--review=false] [--branch B] [--stdin] [--by NAME]` | Start a small or medium request's work once its request runner is done: a `fix` (route `fix`) or `code` (route `code+review`) runner carrying the ticket, in a worktree on the `branch.pattern` branch cut from the base branch. Its first step commits the draft card as `handbook/product/requests/<KEY>.md`. A review runner follows for a medium request, route `code+review`, or a card naming a `review.paths` path. `--stdin` passes the user's answers to the card's open questions. A large request, or one on an initiative route, is refused: record it `ready` on route `initiative:<slug>` and start its delta pack with `hrk project initiative pack <KEY>` (a scope request: `initiative pack <epic KEY> --stdin`); a branch that exists or a pattern the kit cannot fill asks for `--branch`. The request moves to `in-progress`, `in-review` when the runner is done, and `merged` when cleanup finds its branch merged. |
| `project request set <KEY> <ready\|backlog\|rejected\|merged\|released> [--class C] [--route fix\|code+review\|initiative:<slug>] [--title T] [--note TEXT] [--by NAME]` | Record the user's decision on a request, a rejected one included. `ready` takes the class and route from the flags, else the runner's report, and waits for that report; `--class` and `--route` go only with `ready`; a large request takes an initiative route, a scope request its own initiative's; `rejected` needs `--note`. `merged` records a branch merged where cleanup does not see it (refused while its runner works); `released` follows `merged`. Relay a note that the runner's title was withheld, and ask the user for `--title`. |
| `project request list [--project NAME]` | Every request of the project with its status, class, route and latest runner. |
| `project request sync [--project NAME]` | Live projects' records commit point: on the current branch, never the base, commit the cards of `backlog` and `rejected` requests (copying the request runner's draft when the checkout has none) with the rendered records, the backlog's `## Requests` table among them. Refused, naming it, while such a request has no card and no draft, or a card names another key or looks like it holds a secret or contact details. |
| `project release notes --version V [--date YYYY-MM-DD] [--project NAME]` | Release every `merged` request: read each card's Changelog line, drop `internal` lines and ticket keys, write `## V — date` at the top of `files.changelog` (else `CHANGELOG.md`), mark them `released` and commit with the records on the current branch, never the base. Requests become `merged` when cleanup's merged check finds their work branch merged, or through `request set <KEY> merged`. Cards are read as committed on the branch; refused while a merged request's card is not committed or has no line, naming it, and for a line that still holds another project's ticket key or only keys. Inserted below an `Unreleased` section. On a failure after the write it puts the changelog back and prints the retry command. With `release.notes` naming the repository's own release tool, it prints the lines for that tool and edits no file. |
| `project initiative pack <KEY> [--slug S] [--stdin]` | Live projects only: for a request `ready` on route `initiative:<slug>`, record the initiative and start the `delta-pack` runner, which writes `handbook/product/initiatives/<slug>/pack-v<n>/pack.md` and commits it on the current branch. Refused on the base branch or a detached HEAD. See **Initiatives on a live project** below. |
| `project initiative approve\|changes\|reject <slug> --by NAME` | Record the user's outcome for the highest committed pack and commit the records. Only on the user's word, naming them: never decide it yourself. `approve` refuses a pack whose phases do not check; `changes` takes `--stdin` feedback for the runner; `reject` needs `--note`. |
| `project initiative run <slug> [--dry-run]` | Start the phases of the approved pack: one `code` runner per phase carrying its ticket, on the phase's branch cut from the base, `--after` the phases it depends on, reviewed when it has a migration or touches `review.paths`; each phase's ticket becomes a request. Run it again after a phase failed: done and running phases are kept, and a kept phase missing its review gets it. A dependent phase starts when its dependencies' runners are done, not merged, so it lacks their unmerged work; `--dry-run` and `initiative status` say so. `--dry-run` prints the waves and starts nothing. Refused while the base lacks the approved pack (merge the branch holding it first), while the gate is not approved or was reopened, on a closed initiative, for a ticket whose request has work of its own, while a phase the approved pack dropped is unfinished, and for a done or running phase whose title or migration the pack changed. |
| `project initiative close <slug>` | Once every phase's runner is done, reviewed when the phase takes a review, and its branch merged (cleanup's check runs first), and no phase the pack dropped is unfinished, record the initiative closed, settle its epic and waiting scope requests as merged, and commit the records with the epic's card (copied from its request runner's draft). Refused with the list of what is missing, a phase card that still holds the template's changelog line or an epic without a card among it; no release branch, no changelog. |
| `project initiative list\|status [<slug>]` | The initiatives with their gates, or one initiative with its phases, each phase's runner and what blocks it, and its next step. |
| `project forget <name> [--yes]` | Drop a project from the registry; the repository is left alone. |
| `project run <stage> [--stdin] [--after t1] [--gate auto\|human]` | Start a discovery stage runner from the kit's template. Refuses a stage whose gate is not approved yet, and every stage on a live project. A `pack` given `--after` is held for `release` unless `--gate auto`. |
| `project approve <spec\|pack> --by NAME [--note TEXT] [--waive-pack]` | Record the user's approval of the committed version and commit the project's records. |
| `project changes <spec\|pack> --by NAME --stdin` | Record that changes were requested and send the feedback to the stage's runner. |
| `project reject <spec\|pack> --by NAME --note WHY` | Record a rejection. |
| `project decide --stdin` | Keep one decision of the user's in the decision log. |
| `project cr decide <n> <now\|next\|backlog\|reject> [--blocking] [--note TEXT]` | Record the user's decision on a change request. Refused on a live project, where requests replace change requests. |
| `project backlog add --stdin` | Keep an idea for later; no runner starts. |
| `project dep add <name> --owner user\|vendor\|runner [--milestone M2] [--secret-location WHERE] [--workaround TEXT]` | Record something the project waits on outside itself. |
| `project dep set <Dn> --status needed\|requested\|ready` | Change its status; `ready` lists the held tasks that wait for it. |
| `project share <stitch\|lavish-hosted> <on\|off>` | The user's opt-in to share work outside this machine. |
| `project milestone start <M>` | M0: the scaffold runner, then its close runner. Later milestones: the plan runner. |
| `project milestone chain <M>` | Spawn the feature, integrate and close runners from the committed plan. A `state check: <rule>: …` warning after it, or after `cleanup --yes`, means a kit bug: relay the line to the user as is; the command still succeeded. Run it again after a failed runner, even while others run; done and unfinished nodes are kept, and a queued runner whose node or parents changed is replaced (`replaced <stage>: <old> → <new>`). A live runner whose node changed: stop it and chain again; a done one: give the node a new id. A done milestone: reopen it first. |
| `project milestone done <M> [--merged-commit SHA]` | After the user merged `release/<M>` and pulled: commit the records and tag the release locally. The notes it finds must be the close branch's, not a release merged before a reopen. |
| `project milestone reopen <M> --reason WHY` | Put a done milestone back in progress and delete its local tag. |
| `project milestone close <M>` | A new close runner on `release/<M>-r<k>` after a reopen or a failed close. |
| `project graduate [--export DIR] [--yes]` | Remove the discovery folder in one commit and tag the commit before it locally. Without `--yes` it only checks. |

A project's runners report to the owner `project:<name>`, and its news reaches a main session working inside the project's repository, and one started with `hrk main --project <name|path>`, from the moment it was attached. `hrk main --project` keeps the attached names for the folder, so the auto re-arm hook, `wait` and a later `hrk main` keep watching them; `--project` again replaces them, `--no-projects` clears them, and `hrk main` prints the attached list after every change and whenever there is one. Inside the session `hrk main` started, attach with `hrk main --project <every name to watch>`: the hook reads it at its next look. `hrk new` and `project register` attach nothing and print that line. In a session without the hook, `wait --project <name|path>` (repeatable) adds a project for that wait only; beside the hook it only gets `already waiting`. A name that is not registered, or a path in no project, is refused with the list of registered projects. `list` still includes every registered project.

### New project

1. Ask in one message for the folder, the remote URL (or none), an optional reference repository to learn from, and the team size: solo, small (2-5 people) or large (6 or more), passed as `--team`. Never accept a URL that holds a password or token; `new` refuses it.
2. Brief with the exact `new` command and end with "Start?".
3. On yes, run it with the user's idea through `--stdin` and a quoted heredoc, or `--brief FILE` for a brief file:

   ```sh
   hrk new ~/code/demo-app --remote git@github.com:me/demo-app.git --stdin <<'EOF'
   <the user's idea, as given>
   EOF
   ```

4. Relay the output, including any `not added`, `not created` or `not registered` line. Tell the user the original brief stays on disk, untracked, and is never committed.

`new` refuses a folder that already holds files: ask the user before adding `--allow-non-empty`. For an existing git repository, run `hrk project register <path> --team <size>` instead, then `hrk project check <name>` and fill the process standard as below. When the repository already runs in production, ask the user whether to adopt it as a live project, and adopt it as described under Adopting a live repository; once `project check` lists no missing required item and no required file that M0 writes (no M0 runs on a live project), run `hrk project adopt finish <name>` on a branch other than the base branch. A live project never commits on its base branch: when a kit command refuses there, ask the user for the branch name and create it with the command the refusal prints.

### Adopting a live repository

Every adopt step fetches the base's remote first (`git fetch --quiet --tags`, 90 s, never pull, merge, checkout or prune) and reads the base at `origin/<base>`. When the fetch fails, the read-only steps warn and go on; `adopt apply`, `adopt finish` and the `adopt-docs` and `adopt-baseline` runs refuse with `could not fetch <remote> ...; retry once the remote is reachable, or pass --allow-stale-refs to continue on the refs as they are`. Relay that to the user and add `--allow-stale-refs` only on their yes. A warning that the local base is behind names the fast-forward command: give it to the user; never run it. When status says the repository moved many commits since the audit, suggest `hrk project run adopt-audit --project <name>` (or `adopt stale` on a live project).

1. Ask for the path and the team size, then run `hrk project adopt <path> --team <size>`. It registers the repository and spawns the `adopt-audit` runner, which commits nothing.
2. When the runner reports done, read its `audit.md`, then import its gaps with the command `adopt` printed (import again after every later report of the runner, such as after a revision you sent it; status says when): `hrk project adopt decide <name> --import-gaps <out folder>/gaps.yaml`. The output lists each gap with its options and recommendation; `project status` lists the undecided ones and the next step.
3. Ask the user only about the gaps marked for the user, at most five questions per round, in one message. Each question names the gap, what the docs say against what the repository does, the options (`keep` the repository's way, `move` new work to the kit's standard, `skip` as not applying), the recommended one and its value. Never decide a gap for the user yourself.
4. Record the answers in one command, a line per gap, quoting values with spaces: `printf '%s\n' 'A1 keep "PR into main; each deploy is a release"' 'A6 move' | hrk project adopt decide <name> --stdin`. Repeat steps 3 and 4 until no gap for the user is undecided.
5. Show the user the remaining gaps with their recommendations; on yes, run `hrk project adopt decide <name> --accept-recommended`, or record what they want instead with `--stdin`.
6. Make sure `branch.base` is recorded (`hrk project process set --project <name> branch.base=<branch>`; the adoption never guesses it). Ask the user for the adoption branch name (named as `branch.pattern` says), create it from `origin/<base>` with the command a refusal prints, then run `hrk project adopt apply <name> --dry-run`, show the user the values, each `key: old -> new` replacement and the handbook steps, and on yes run it without `--dry-run`.
7. Fill what the process standard still misses as below, then run `hrk project run adopt-docs --project <name>` and `hrk project run adopt-baseline --project <name>`; the second waits for the first. Read their reports; send a revision for what is wrong. Never let a runner reconstruct the original requirement: it writes "Cần bổ sung" or "không rõ" for what the repository does not show.
8. Once the user has reviewed the branch, run `hrk project adopt finish <name>` on it; it refuses while `handbook/product/adoption.md` is not committed, a gap is undecided, a finished audit's gaps are not imported or a required file is missing (it says `create and commit <path>`). The user merges the branch into the base before any request starts, since requests are cut from the base (`project status` asks for it until then); the kit never pushes or opens a pull request.
9. On a live project, a runner whose change alters behaviour that `handbook/product/as-built.md` describes updates it in the same branch. `project status` warns when a section is stale; `hrk project adopt stale <name>` names the sections and the commits.
10. Everything the kit commits into the repository is tool-neutral: the generated records open with `<!-- Generated from the project record. Do not edit by hand. -->`, gaps are committed without the audit's text, decision lines describe the change without commands or task ids, and stage runners keep tool names, task ids and home paths out of what they commit. When the user wants a recorded gap value of a live project reworded, such as one naming the kit, run `printf '%s\n' 'A18 keep "<new value>"' | hrk project adopt decide <name> --stdin --by <who>`, then `hrk project request sync --project <name>` on a branch other than the base; for a process key, also run the `process set` it prints. Record `branch.pattern` as the pattern alone, without an explanation after it.

### Process standard

Each project keeps its team's process standard in `handbook/foundation/process.md`: links, keys, patterns and short rules, never a secret. The checklist scales with the team size; `project check` and `project status` list what is missing. A missing required item blocks `project approve spec` and `project milestone start M0`, and there is no waiver; a missing recommended item only warns.

1. When status, check or a refusal lists missing items, ask the user for every missing cell in one message: the required ones and the recommended ones, each with its example. With no team size yet, ask for it first and record it with `project team <size>`.
2. Record every answer in one command: `hrk project process set --project <name> jira.key=ABC "branch.pattern=feat/ABC-<n>-<slug>" ...`. Quote values with spaces or `<>`. For a Jira project, once the discovery ticket exists record `jira.ticket.discovery=ABC-12`, and the epic of each milestone as `jira.epic.M0=ABC-40` before its plan runs; the kit's commits then carry the key, and without a key they stay as they are. A file item (`files.*`) takes the path where the file lives, only when it is not the usual one. For a project that already runs in production, also ask for `branch.base` (one branch name, such as `main`), `release.branch-pattern` (or `none`), `review.paths` (comma-separated globs of risk areas that always get an independent review, such as `migrations/**, src/auth/**`, with no braces) and `migration.approval`, and record a path for `files.changelog` only when the repository keeps it elsewhere, and `release.notes` only when the repository writes its changelog with its own release tool (its command, such as `pnpm release:prepare`; unset means `kit`); `files.backlog` and `files.requests` stay at their usual paths, which the kit writes. These items are recommended, never required.
3. File items (AGENTS.md, conventions, test strategy, PR template, CODEOWNERS and the like) are written by the M0 runner from the values; they count as missing only once M0 is done. For a registered repository that already has them, check finds them at their usual paths.
4. The handbook layout (product/, foundation/, adr/, runbooks/, process/, each file with fixed sections) is the default for projects made by `new`. A registered project keeps its own docs: its missing handbook files only warn until the user opts in. Offer `hrk project handbook apply <name> --dry-run`, show the steps, and run it without `--dry-run` only on the user's yes; it never overwrites, moves or renames a file.

For a small or large team the checklist asks for the Jira board link, project key, ticket key pattern and workflow statuses, and branch, commit and pull request naming that carry the ticket key. Never call Jira; record what the user gives.

### Where are we

At the start of a session that touches a project, and when the user asks "where were we?" or "đến đâu rồi?", run `hrk project status <name>` and relay it. It reads only the kit's record and tasks, so it works with herdr down.

### Discovery stages

`project status` names the next step; follow it. The stages are `intake`, `spec`, then, after the spec is approved, `ux`, `design` (after `ux` for a UI project), `architecture`, `roadmap` (after `architecture`) and `pack` (after `roadmap` and `design`). Chain them with `--after`, and pass the user's notes with `--stdin`. A stage other than a gate is a report the user may veto; it is never held, except a `pack` chained with `--after`: it waits so the user can review the earlier stages first. Ask the user, then `release` it. Before UX or prototype work, run `hrk doctor --tools` and tell the user which optional tools are missing. A `warn state: <rule>: …` line of `doctor` names broken kit state with its `fix:`; relay it, and never repair state files by hand.

The `ux` and `design` runners first sample the one or two main screens and ask one direction round through `needs-human`: layout, navigation and density for `ux`; for `design`, pick, combine or another round of at least two visual directions. Relay the sample paths and every option in one message, suggest viewing the samples with Lavish when it is installed, and pass the user's choice with `answer`. The round is a question, not a gate. Notes that ask to skip the round, or give a design system to follow, skip it.

Runners never share work outside this machine (Stitch, hosted Lavish) until the user runs `project share … on` themselves.

### Gates

Two gates stop the project: the spec and the stakeholder pack. Only the user passes them.

1. Spec done: present it and ask. `approve spec` is refused while the process standard misses a required item: fill it first (see Process standard). Record the answer with `project approve spec --by <name>`, `project changes spec --by <name> --stdin` with the feedback, or `project reject spec --by <name> --note WHY`.
2. On a lite-track project, add `--waive-pack` to `approve spec` only when the user chooses to skip the pack; it is refused once the pack has an outcome. With the pack waived, M0 starts without a roadmap; before M1, run `project run roadmap`: the next `milestone start` imports the committed roadmap proposal.
3. Pack done: point the user to `pack.html` and `pack.pdf` in its output; the user shares them with the stakeholders. Record their outcome the same way with `pack`. Approving the pack imports the roadmap.
4. A gate that says the spec or pack changed since its approval is open again: present the changed artifact and record the user's new outcome.

### Change control

- A change the user asks for after the spec is approved: `echo "<the change>" | hrk project run change --stdin`. Its runner reports the class as `decided: class -> tweak`, `within-milestone` or `scope`, and the impact file as output.
- Ask the user, then `project cr decide <n> now|next|backlog|reject`. A tweak goes to the runner building that part with `send` instead. A scope change decided `now` while a milestone runs needs `--blocking`; one decided `now` or `next` after the pack was approved needs a new pack approval (`project run pack`), and the output says so.
- An idea for later: `project backlog add --stdin`. A decision the user made in chat: `project decide --stdin`.
- Something outside the project, such as sandbox keys: `project dep add`. Record where a secret is kept with `--secret-location`, never its value. Spawn runners that need it with `--gate human --reason "needs D<n>"`; when `project dep set D<n> --status ready` lists them, `release` each.
- These records reach the repository with the next gate outcome or milestone commit.
- On a live project, requests replace change requests: `project run change` and `cr decide` are refused there; follow **Requests on a live project**.

### Requests on a live project

Each piece of work on a live project is a request named by its ticket key. The kit never calls Jira; the user moves the ticket.

1. Brief: ask in one message for the ticket key, the brief (a file path, or the text to pipe), a short title and the source (such as "Jira GCD-25; chat 2026-12-10", with no names of private people or contact details), the class when the user already knows it, and a backlog item it takes up (`--from B<n>`), if any. End with the exact command and "Start?".
2. On yes, run it, with the brief as given through a quoted heredoc or `--brief FILE`:

   ```sh
   hrk project request GCD-25 --project goflex --title "Filter chats by agent" --source "Jira GCD-25" --stdin <<'EOF'
   <the user's brief, as given>
   EOF
   ```

   Tell the user the original brief stays on disk, git-ignored, and is never committed. A refusal that git does not ignore the brief names the rule to fix, one about a symbolic link names the link, and one about files an earlier attempt left names the `rm` command; relay them, and never work around them.
3. When the request runner reports, relay any `warning: the main checkout … changed` first: the runner commits nothing, so ask the user before keeping what it changed. Then read its draft card (its `--output`) and relay the class, the route, the risk flags, any patch-storm warning and every open question in one round, each with the runner's recommended option. The card is a draft: the user may ask for changes, which you `send` to the runner.
4. When the user agrees with the class and route, start the work with their answers on stdin:

   ```sh
   hrk project request start GCD-25 --project goflex --stdin <<'EOF'
   <the user's answers to the card's open questions>
   EOF
   ```

   When the user changed the class or route, record it first: `hrk project request set GCD-25 ready --class medium --route code+review`. Relay the start line: the kind, the branch, the base and whether a review follows and why. Pass `--review` or `--review=false` only when the user asks. Otherwise record `backlog`, or `rejected --note WHY`; to take back a rejection, `request set GCD-25 backlog` or `ready`; never take the key in again. A large request, or one on an initiative route, is refused: it goes to an initiative (below).
5. When the work runner reports done, the request is `in-review`: relay the branch to merge through the user's pull request. The kit marks it `merged` when cleanup finds the branch merged; when the user merged it into a branch cleanup does not compare with, record `hrk project request set GCD-25 merged`. A work runner that failed leaves the request `in-progress`, and a pull request the user closed or a review that rejected the work leaves it `in-review`: ask the user, then `request start GCD-25 --branch <new branch>`, or record `backlog` or `rejected --note WHY`. A start refused because another runner carries the ticket: relay its id; the user waits for it or stops it.
6. A request set `backlog` or `rejected` gets no code to carry its card: on a branch other than the base, `hrk project request sync --project <name>` commits its card with the backlog; have that branch merged into the base before such a request is started later, or its runner's card meets the synced one in an add/add conflict (`request start` warns and prints the fix). At a release, on the release branch, `hrk project release notes --project <name> --version vX.Y.Z` writes the changelog from the merged requests' cards; relay a refusal that names a card without a line, and ask the user for the line or `internal`, committed in the card. A request reaches `merged` as step 5 says; release notes has nothing to release before that. `request sync` refuses while a request in backlog or rejected has no card and no draft, or a card names another key or holds contact details or a secret: relay it. The user edits the wording in the pull request.

### Initiatives on a live project

Large work is an initiative: a request made `ready` on route `initiative:<slug>`, approved through its own delta pack, run as phases and closed once they are merged: request, initiative pack, approve, run, close, then release notes. The user owns its gate; you only record what they decided.

1. The checkout must be on a branch other than the base: if `initiative pack` refuses, relay the `switch -c` command it prints, named as `branch.pattern` says, and let the user run it or ask you to. Then `hrk project initiative pack GCD-19 --project <name>` (pipe notes with `--stdin`).
2. The runner may ask, through needs-human, for the ticket keys of its phases: the kit never calls Jira, so the user gives them. Relay its other open questions in one round with its recommended options.
3. When it reports done, relay the pack path, its phases (`hrk project initiative status <slug>`) and its open questions, and ask the user to read the pack. Record their word: `hrk project initiative approve <slug> --by <their name>`, `changes <slug> --by <name> --stdin` with their feedback, or `reject <slug> --by <name> --note WHY`. Never approve on your own judgement. An approval refused because the phases do not check: `send` the error to the runner, which writes the next version.
4. A request that changes an approved initiative's scope: take it in with `--class scope --initiative <slug>`; the gate reopens until a new pack version is approved, so start one with `initiative pack <epic KEY> --stdin`, describing the change. When the user rejects that request or puts it in the backlog, the gate no longer waits on it. A pack edited, renamed or deleted after its approval reopens the gate too. `initiative pack` refuses while the initiative's runner is still working: wait for its report, then revise through `initiative changes`.
5. Once approved, have the user merge the branch holding the pack into the base (each phase is cut from the base and its runner reads the pack first; `run` refuses until then), check the waves with `hrk project initiative run <slug> --dry-run`, then `hrk project initiative run <slug>`. Relay each phase's runner, branch and review. Small and medium requests keep running beside the phases. A phase that depends on others starts when their runners are done, not when their work is merged: it does not hold their unmerged work, and its runner asks through needs-human when it needs that work. A phase ticket must be the phase's own: a request with work of its own is refused, so ask the user for a new ticket in a new pack.
6. A phase that fails or is stopped blocks the phases after it: `initiative status <slug>` names it. Ask the user, then run `initiative run <slug>` again: done and running phases are kept, the failed one and those waiting on it run again. Never start a phase's request with `request start`. When a later pack drops a phase whose request is unfinished, `run` and `close` refuse until its runner is stopped and the user records the request `backlog`, `rejected` or `merged`.
7. Each phase's runner reports its branch: the user merges it through their pull request, and cleanup marks its request `merged`. When every phase is merged, `hrk project initiative close <slug>`; relay a refusal's list as it is. Close makes no release branch and writes no changelog: the release notes publish the merged requests next.

### Milestones

1. M0: brief the reference repository, the stack and the user's proposals, then `project milestone start M0`. It is refused until the pack is approved or waived, while a scope change waits for a new pack approval, and while the process standard misses a required item. Its runner writes AGENTS.md, the PR template, the conventions and the CI checks from the recorded values; relay a `warning:` about missing recommended items.
2. M1 and later: `project milestone start M<n>` spawns the plan runner. Its `done` line lists `decided: …`, the open questions it answered with the recommended option: relay them first and give the user a turn to veto; `send` a change. Then `project milestone chain M<n>`. A chain refused for an open question without an answer: ask those questions in one round and `send` the answers to the plan runner.
3. A feature runner failed: `send` it the failure, or run `chain` again, without waiting for the other runners; done and unfinished nodes are kept and stale queued runners are replaced. A child whose parent branch was deleted before its merge fails with `parent branch <b> is gone`: rerun the parent through `chain`.
4. The close runner's `done` names `release/M<n>`. The user pushes it and merges it through a pull request; never merge or push for them.
5. When the user says it is merged: `project milestone done M<n>`, and relay the tag and the release notes. The tag is local; the output prints the push command for the user. After a squash or rebase merge, add `--merged-commit <sha>`.
6. A done milestone needs fixes: `project milestone reopen M<n> --reason WHY`, fix on the branch the release came from, then `project milestone close M<n>` for a new release branch, and the same merge and `done`. The close runner's stage rules only allow `handbook/`, so a code change after it goes through a new `fix` runner on the release branch (`--kind fix`), no new flag. A `code`, `flow` or `fix` task spawned with `--project` may change code; `spawn` prints which write rule it got. A failed close runner: `project milestone close M<n>` too.

A project spawn prints `note: N runners of <name> are active …` above the project record's `parallelWarning`: mention it once; nothing was blocked.

### Graduate

Suggest it once, after M1 is done. `project run graduate` writes the evergreen requirements and copies the approved pack and open change requests out of the discovery folder. Then run `project graduate`, which only checks, show its output, and add `--yes` on the user's word. Tell the user that graduation does not purge history: every committed discovery file stays reachable through the `discovery-archive` tag. After it, discovery stages are refused; `project run pack` still builds a new pack from the requirements after a scope change, and `approve pack` clears the re-approval.

### Runners of a project

Spawn with `--project <name>`. The task works in the project's folder, its tab opens in the project's herdr workspace, and its news reaches you as `project:<name>`. A spawn whose folder (`--cwd`, else the current one) lies in a project is a project task without the flag. `events --learning --project <name>` shows the project's numbers.

### Telegram

- `meta: project status <name>`: the user sent `status <name>`. Run `hrk project status <name>` and reply with its output.
- `ambiguous: "status <name>" could be an answer for t3; …`: a task is waiting, so ask on Telegram whether the user meant the answer for that task (`#t3 status <name>`) or the project status.
- `meta: user approves spec of <name>; confirm and run …`: the user sent `approve spec <name>` (or `pack`). Confirm with them, then run the printed command with `--by`.
- `ambiguous: t3 is held (needs D2); …`: a task held with `--reason` starts only on a tagged reply such as `#t3 ok`.

## Plans

`plan run <plan.md|dir>` runs an AgentKit plan (`plan.md` plus `phase-NN-*.md` files) one fresh runner per phase. Use it when the plan has phase files; a plan without them, or a small one, still gets one `spawn --kind flow --skill ak:cook -- <plan.md>` runner.

| Flag | Meaning |
|---|---|
| `--dry-run` | Print the waves (phase, dependencies, scope size, why a phase runs alone) and spawn nothing. Put this in the brief. |
| `--parallel N` | Most phases at once (default 2). Only phases with declared, disjoint write scopes run side by side. |
| `--branch NAME` | Branch of the run's worktree, after the repository's convention. Refused on a rerun that already has a checkout. |
| `--kind`, `--agent`, `--claude-config`, `--language`, `--skill` | As for `spawn`, for every phase runner (default kind `flow`, skill `ak:cook`). |
| `--gate human` | Hold every phase after the first for `release`. |
| `--review required\|skip` | Overrides `plan.md`'s `review` key. `required` adds an independent read-only review runner on another harness. |

- The first phase opens the worktree; every later phase works in the same checkout and branch, so the user gets one branch and one pull request.
- When a phase is `done`, the kit checks its commits and the checkout against the phase's declared files and sets the phase file's `status: completed`. A phase that changed files outside its scope, or left uncommitted files, holds the next wave: `tN held · … (phase 3 changed files outside its scope: a.go; release to continue)`. Ask the user before `release`; they may prefer to `send` the runner a fix first.
- `plan-done` names the report `<plan dir>/reports/plan-run-<YYMMDD-HHMM>.md`, with each runner's claim next to the kit's check, and `N/N phases done, K verified in scope`. Relay both.
- After a failed or stopped phase, `plan run` again resumes: done phases are kept and the checkout is reused. It refuses while a phase is still running or held.
- Review: `plan.md` frontmatter `review: required|skip`, `review_after: <phase>` (the first phase later phases build on) and `review_agent: <spec>`. The first review runs after the wave holding `review_after`, and the next wave fixes its verified findings in its own scope; a final review of what changed since runs before `plan-done`, and a fixup runner follows it unless the verdict is `pass`. `--dry-run` lists them for the brief. Relay `plan-done`'s review verdict and the review report path (`<plan dir>/reports/review-<YYMMDD-HHMM>.md`); on `fix`, say what the fixup runner did. `review-verdict` and `fixup-skipped` are progress, never news.
- Runners never edit plan status; the kit does.

## Long briefs

A one-line task needs only the brief bullets in SKILL.md. A long brief (several runners or phases, several files, or work that needs inputs from elsewhere) also states, for the work as a whole or per runner:

- **Done condition:** what can be observed when it is finished, such as a command that exits 0, a file that exists, or a behavior the user can try. Not "improve X".
- **Inputs:** the sources the runner reads, as paths, issue or plan numbers, or an earlier task's output file. Pass summaries and paths, never a transcript.
- **File ownership:** which runner may change which files or folders. No two runners that run at the same time share one; when they must, chain them with `--after`.
- **Checks:** the commands to run, through `hrk heavy --` for tests, lint, typecheck and build, and what a pass looks like.
- **Stop conditions:** what makes the runner stop and report instead of pressing on, such as a failing check it cannot fix in scope, a decision with real trade-offs, or a file outside its ownership. A decision it settles itself goes in its `done` report as `decided:`.
- **Prerequisites still missing:** only what is missing after you inspected the repo, docs, config and live state, such as a key, an account, an approval or another task's result. Do not ask the user what the repo answers. Record an outside thing with `project dep add`, naming where a secret is kept and never its value, and hold the runner that needs it with `--gate human --reason "needs D<n>"`. When nothing is missing, say so in one line.

This adds no approval step: it is the same brief and the same "Start?". Leave a field out when it does not apply.

## spawn flags

| Flag | Meaning |
|---|---|
| `--kind NAME` | `code`, `flow`, `fix`, `research`, `report`, or a kind from the user's config. |
| `--agent SPEC` | `claude`, `codex`, `pi` or `omp`, with optional `:model` and `:effort`. `pi` and `omp` require the model, as `provider/model`: `pi:openai-codex/gpt-6-luna:high`. |
| `--worktree`, `--no-worktree` | Override the kind's worktree choice. |
| `--branch NAME` | Name of the new worktree branch, following the repository's convention. An existing branch is refused before a task is recorded; to continue on one that has a worktree, use `--no-worktree --cwd <worktree>` from the main checkout. |
| `--base REF` | Git ref a new worktree branch starts from. Default: origin's default branch, such as `origin/main` (else local `main`/`master`, else HEAD), or the single worktree parent's branch with `--after`; the `starting` line names it. |
| `--skill NAME` | Skill to invoke first, such as `ak:cook`. |
| `--review` | Queue a read-only review runner on another harness after this `flow` or `code` task, in its checkout. Only with the user's yes in the brief; refused for `fix`, `research` and `report`. `--review=false` skips a kind's `review: true`. |
| `--after t1,t2` | Start when every listed task is `done`. |
| `--gate auto\|human` | `human` holds the task for `release`. |
| `--reason TEXT` | With `--gate human`: why it waits, such as `needs D2`. A bare Telegram `ok` does not release it. |
| `--title TEXT` | Short title; by default it comes from the prompt. |
| `--language NAME` | Language of the runner's report summaries and questions, such as `Vietnamese`. Default: the config's `language`. |
| `--claude-config DIR` | Claude config folder (account) of a Claude runner: a path, or a name such as `claude2` for `~/.claude2`. Default: the main session's. |
| `--mcp` | Keep the user's MCP servers in a Claude runner, which starts without them. Only when the task needs an MCP tool. |
| `--cwd DIR` | Folder the task works in; by default the current folder, or the project's folder with `--project`. |
| `--project NAME` | Registered project the task works for. It opens in the project's workspace and reports to `project:NAME`. Default: the project holding the task's folder, if any. A `code`, `flow` or `fix` runner may change code besides the docs its task names; `research` and `report` write only those docs, and `spawn` prints which rule the task got. The docs are files under `handbook/`, never `plans/`, `docs/` or agent folders. On a live project they follow the repository: `plans/` and `docs/` too when HEAD tracks them and git does not ignore them, and the plain paths the process standard records (`files.*`) unless ignored; never `files.backlog` or `files.changelog`, which only the kit writes (`project request sync`, `project release notes`), so a runner writes its changelog line in the request card's Changelog line section, or in its report when the task has no card. |
| `--ticket KEY` | Ticket key the runner's commits carry, such as `GCD-25`, placed as the project's `commit.format` says. Needs a project task. Without it a task with no stage carries no key. When `--branch` is not given and the project records `branch.pattern`, `spawn` prints a suggested `--branch` built from the pattern, the ticket and the title; pass it on the next spawn if the user wants it. |

Picking an agent: the brief names each runner's harness, model and effort with one reason. Go below the kind's default for simple work, such as `--agent claude:claude-sonnet-5-5:low` for a doc edit, a rename or a one-line fix. Use a strong model and high effort only for multi-file design, root-cause hunts or live experiments, such as `--agent claude:claude-opus-5-5:high` for a cross-module refactor.

## Task statuses

`queued` (waiting for parents) → `held` (human gate) → `starting` → `running` → `done`, `needs-human`, `failed` or `stopped`. A `needs-human` task returns to `running` after `answer`. A parent that fails or stops, however it fails, fails its waiting children with `parent <id> failed` or `parent <id> stopped`.

## News that wait reports

Lines marked *quiet* never wake you alone while other tasks run: they come first with the next line that does, with `idle`, or at the latest 50 minutes after your last turn. `wait --all-news`, `wait --task` and `wakeOn: all` wake for them too. `wait --task` keeps its own cursor and works beside the hook.

| Line starts with | Meaning | What you do |
|---|---|---|
| `tN done` | Finished; *quiet* for a chain step whose next task has not started, or a `plan run` phase, when it has no `decided:`; `decided: …`, `git: …`, `tab closes HH:MM` or `tab kept`, summary and outputs follow | Relay `decided:` first, so the user can veto; remind about uncommitted or unpushed work; offer `keep <id>`. A review runner's `done` starts with `Verdict: pass` or `Verdict: fix` and names its report: relay both. On `fix`, offer `send <writer id>` with the report path while the writer's tab is open, or a new runner. |
| `tN needs-human` | The runner asks a question, or a round: `N questions` and one numbered line each; `attempt N` when the runner continues in a fresh session after a context handoff | Ask the user, all of a round in one message, then `answer` once, such as `1a 2b`, the same way for any attempt. An answer refused as `for attempt N of tN, which ended`: ask the user again. |
| `tN held` | A `--gate human` task waits; `(reason)` when held with `--reason` | Ask the user, then `release`. |
| `tN failed` | The runner or its launch failed; may carry `git: …` | Relay the reason; offer to retry with a new `spawn`. For `usage limit reached`, offer another `--agent` or `--claude-config`, and mention `quotaFallback` in the config. For `runner lost: herdr pane gone` (herdr or the machine restarted), relay it and offer a new `spawn`; `show <id>` names the worktree and branch with the partial work. |
| `tN stalled` | `blocked on a prompt: …` quotes the prompt the agent waits on; `no progress for N min …` or `retrying for N min` means it stayed busy without progress after a nudge and an interrupt; `idle at its prompt for N min …` means it sat idle without reporting after a nudge; `prompt not submitted`, `first prompt not taken` or `first prompt not confirmed` means the first prompt was typed but the agent never took it, even after the kit's one retry | Relay the quoted text as is; offer `focus <id>` or `peek <id>`. For an idle runner, `peek` it and `send` it what it waits for or a reminder to report; for a first prompt not taken, `peek` it, then `focus <id>` or `send` the prompt again. The runner stays open. Never chase `blocked`, `unstalled`, `nudged` or `interrupted` progress events. |
| `tN processes-left` | *Quiet.* Processes the closed runner started still run, with pids and commands | Name them to the user; never kill them yourself. |
| `tN turn-ended-unreported` | The runner stopped without reporting | `send` it a nudge to report, or tell the user. |
| `tN usage-limit` | The runner's screen shows its agent's usage limit and no `quotaFallback` agent is left | Tell the user; offer a new `spawn` with another `--agent` or `--claude-config`, or waiting for the reset. |
| `tN api-error` | The runner's turn failed twice in a row on an API error (lost connection, overloaded or failing server); it waits at its prompt | Tell the user; once the connection or the API is back, offer `send <id>` with "continue". |
| `tN stopped` | *Quiet.* Stopped by `stop` | Relay it. |
| `tN cleanable` | *Quiet.* Its branch is merged and its worktree is clean | Ask the user, then `cleanup --yes <id>`. |
| `tN plan-done` | Every phase of a `plan run` is done; `out:` is the run report | Relay the verified count, the report path, and the final review's verdict and fixup when the line names them. |

## Context handoff

A runner near its context limit is asked once to hand off: it writes `out/handoff-a<N>.md`, runs `report handoff`, and attempt N starts in the same tab and checkout. The `context-low`, `handoff` and `processes-carried` events are progress, never news: do nothing. `show <id>` prints `context: attempt 2 (handed off from …) · 3 compactions`. Telegram tags name the attempt from the second on, such as `#t3a2`; pass such replies to `answer --from-telegram` unchanged. `contextHandoff: false` in the config turns it off.
