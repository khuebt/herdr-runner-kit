package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/herdr"
	"github.com/khuebt/herdr-runner-kit/internal/install"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/telegram"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
	"github.com/khuebt/herdr-runner-kit/skill"
)

// telegramChannel is the official Telegram channel plugin. The main session
// runs it, so replies on Telegram reach the main agent.
const telegramChannel = "plugin:" + telegramPlugin

// mainSettings enables the plugin for the main session only. It stays
// disabled in settings.json, so no other session starts its bot poller.
const mainSettings = `{"enabledPlugins":{"` + telegramPlugin + `":true}}`

var claudeSessionUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func newMainCommand() *cobra.Command {
	var run, resume, noProjects, withTelegram, all bool
	var projects []string
	var agent, name, claudeConfig string
	cmd := &cobra.Command{
		Use:   "main [--resume [<session-id-or-file>]] | main list [--all]",
		Short: "Print, or run, the main session (Claude by default)",
		Long: "main prints the command that starts the main Claude Code session with the " +
			"Telegram channel and the main-agent skill in its system prompt. With --exec it " +
			"runs it and passes the kit's bot token to the Telegram plugin. The plugin is " +
			"enabled for this session only; that does not stop another session that polls " +
			"the same bot, so run only one such session per bot: it answers tasks of every repository. The " +
			"session gets the news of its folder's tasks, of the project whose repository " +
			"holds the folder, and of each project --project attaches. The attached " +
			"projects are kept for the folder, so its auto re-arm hook, hrk wait and a later " +
			"hrk main keep them; --project again replaces them, and --no-projects clears " +
			"them. main prints the attached projects whenever they change or there are any. " +
			"After a reboot, herdr restores the main session without Telegram or the skill: " +
			"exit it and run hrk main --exec --resume in that pane, which resumes the session " +
			"herdr recorded for the pane, else this folder's newest main session, or the one " +
			"whose id follows; it keeps the session's --name label for an id or transcript path. " +
			"Without an id or pane session, --resume --name <label> takes the folder's newest main " +
			"of that label, and --resume alone refuses, listing the labels, when the folder's mains " +
			"carry several. --name <label> starts " +
			"another main of the same repository, with owner <label>@<repository>: it gets " +
			"only the news of the runners it spawns and of the projects --project attaches " +
			"to it, never by repository containment, and starts without the Telegram channel " +
			"unless --telegram asks for it. A label whose main, started with --exec, still runs is refused. " +
			"--agent pi or omp starts an interactive main with embedded " +
			"routing rules and durable news, without Claude setup. These mains support " +
			"outgoing Telegram only; incoming Telegram is unsupported. Authenticate the " +
			"selected runtime first. Bare agents use runtime defaults; model and effort " +
			"use harness:model:effort. Resume accepts only registered sessions of the " +
			"same harness, owner and working directory; it never opens a session picker. " +
			"A resumed Claude session runs under the config folder its recorded transcript is in, " +
			"whatever CLAUDE_CONFIG_DIR the shell has; a --claude-config that names another folder is refused, unless that folder holds the same transcript (a linked projects folder). " +
			"hrk main list shows every main with the command that resumes it. " + mainListHelp,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && args[0] == "list" && !resume {
				var other []string
				cmd.Flags().Visit(func(f *pflag.Flag) {
					if f.Name != "all" {
						other = append(other, "--"+f.Name)
					}
				})
				if len(other) > 0 {
					return fmt.Errorf("hrk main list takes only --all, not %s", strings.Join(other, " "))
				}
				return runMainList(cmd, all)
			}
			if all {
				return errors.New("--all goes with hrk main list")
			}
			if len(args) > 0 && !resume {
				return errors.New("a session id needs --resume")
			}
			if cmd.Flags().Changed("name") && !task.ValidLabel(name) {
				return fmt.Errorf("--name %q: a label is 1 to 32 lowercase letters, digits or dashes, starting with a letter or digit", name)
			}
			spec, err := harness.ParseMainSpec(agent)
			if err != nil {
				return err
			}
			if harness.MainUsesExtension(spec.Harness) {
				if withTelegram {
					return errors.New("--telegram starts the Telegram channel of a Claude main; pi and omp mains have none")
				}
				if claudeConfig != "" {
					return errors.New("--claude-config picks the config folder of a Claude main; pi and omp mains have none")
				}
				return runExtensionMain(cmd, spec, args, run, resume, projects, noProjects, name)
			}
			var sessionID, transcript string
			var session []string
			if resume {
				id, err := resumeID(args, func() string { return paneSession(cmd.Context()) }, name)
				if err != nil {
					return err
				}
				session = []string{"--resume", id}
				// Claude also accepts names and an absolute transcript path.
				// Names have no known ID until Claude resolves them.
				if filepath.IsAbs(id) && filepath.Ext(id) == ".jsonl" {
					transcript = id
					id = strings.TrimSuffix(filepath.Base(id), ".jsonl")
				}
				if claudeSessionUUID.MatchString(id) {
					sessionID = strings.ToLower(id)
				} else if name == "" {
					fmt.Fprintf(cmd.ErrOrStderr(), "note: %s is no session id or transcript path, so its recorded label is not known before Claude starts; to resume a labelled main, pass its --name\n", id)
				}
			} else {
				var id [16]byte
				_, _ = rand.Read(id[:])
				id[6] = (id[6] & 0x0f) | 0x40 // version 4
				id[8] = (id[8] & 0x3f) | 0x80 // RFC variant
				sessionID = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
				session = []string{"--session-id", sessionID}
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			// The launched main's owner; projects go to the main this runs in,
			// unless --name names another.
			owner, attachTo := runner.CallerOwner(cmd.Context(), cwd), currentOwner(cmd)
			if name != "" {
				owner = task.LabelOwner(owner, name)
				attachTo = owner
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			config, setConfig, err := mainClaudeConfig(cmd.ErrOrStderr(), st, claudeConfig, transcript, sessionID)
			if err != nil {
				return err
			}
			// A resumed session keeps the owner it was recorded with, label
			// included, so its env matches what its hooks serve.
			recorded, err := st.LookupMainSessionOwner(sessionID)
			if err != nil {
				return err
			}
			if recorded != "" {
				if err := sameLabel(recorded, name); err != nil {
					return err
				}
				owner, attachTo = recorded, recorded
			}
			var path string
			if run {
				if path, err = exec.LookPath("claude"); err != nil {
					return fmt.Errorf("claude is not on PATH: %w", err)
				}
			}
			// Claimed before the projects change, so a refused launch changes nothing.
			if err := claimLabel(st, owner, run); err != nil {
				return err
			}
			if err := attachProjects(cmd, attachTo, projects, noProjects); err != nil {
				return err
			}
			// One bot allows one poller, so a labelled main, often a second
			// main, starts the channel only when asked.
			argv := []string{"claude"}
			channel := withTelegram
			if _, label := task.SplitOwner(owner); label == "" {
				channel = true
			}
			if channel {
				argv = append(argv, "--settings", mainSettings, "--channels", telegramChannel)
			}
			argv = append(argv, harness.MainArgs(spec, "", "", "")[1:]...)
			var dirs []string
			if setConfig {
				dirs = []string{cmp.Or(config, "~/.claude")}
			}
			targets, err := claudeConfigs(dirs)
			if err != nil {
				return err
			}
			skillFile := filepath.Join(install.SkillDir(targets[0]), "SKILL.md")
			if _, err := os.Stat(skillFile); err == nil {
				argv = append(argv, "--append-system-prompt-file", skillFile)
			} else {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: no skill at %s, so the session starts without the routing rules; run hrk setup, or set CLAUDE_CONFIG_DIR\n", skillFile)
			}
			argv = append(argv, session...)
			if !run {
				prefix, script := "", `export HRK_MAIN=$$; exec "$@"`
				if setConfig && config == "" {
					script = "unset CLAUDE_CONFIG_DIR; " + script
				} else if setConfig {
					prefix = "CLAUDE_CONFIG_DIR=" + harness.ShellQuote(config) + " "
				}
				shown := append([]string{"sh", "-c", script, "hrk-main"}, argv...)
				for i := range shown {
					shown[i] = harness.ShellQuote(shown[i])
				}
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s%s=%s %s=%s %s=%s %s\n", prefix,
					runner.MainOwnerEnv, harness.ShellQuote(owner), mainNewsHarnessEnv, spec.Harness,
					runner.MainSessionIDEnv, harness.ShellQuote(sessionID), strings.Join(shown, " "))
				return err
			}
			warnStalePin(cmd.ErrOrStderr(), "claude", path)
			// Exec keeps this PID, so HRK_MAIN names the Claude process the
			// auto re-arm hook belongs to.
			env := withEnv(os.Environ(), "HRK_MAIN", strconv.Itoa(os.Getpid()))
			// The session's owner, so a spawn from its first turn reports
			// here even from another folder, before the hook records it.
			env = withEnv(env, runner.MainOwnerEnv, owner)
			env = withEnv(env, mainNewsHarnessEnv, string(spec.Harness))
			env = withEnv(env, runner.MainSessionIDEnv, sessionID)
			if setConfig && config == "" {
				env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") })
			} else if setConfig {
				env = withEnv(env, "CLAUDE_CONFIG_DIR", config)
			}
			// Listed before Claude starts, so a main parked before its first
			// turn is already a registered main the job can be linked to.
			if err := recordMainLaunch(st, sessionID, launchTranscript(transcript), owner); err != nil {
				return fmt.Errorf("register the main session: %w", err)
			}
			if channel && os.Getenv("TELEGRAM_BOT_TOKEN") == "" {
				if cfg, err := loadConfig(); err == nil {
					// The plugin's token is in the folder Claude starts in.
					if creds, err := telegram.Resolve(cfg.Telegram, claudeGetenv(os.Getenv, config, setConfig)); err == nil {
						env = withEnv(env, "TELEGRAM_BOT_TOKEN", creds.Token)
					}
				}
			}
			return syscall.Exec(path, argv, env)
		},
	}
	cmd.Flags().BoolVar(&run, "exec", false, "start the main session now, with the bot token from the kit's config")
	cmd.Flags().StringVar(&agent, "agent", "claude", "main harness[:model[:effort]]: claude, pi or omp (bare pi/omp use runtime defaults)")
	cmd.Flags().BoolVar(&resume, "resume", false, "resume a main session after a reboot: the one whose id follows, else the one herdr recorded for this pane, else this folder's newest")
	cmd.Flags().StringArrayVar(&projects, "project", nil, "also get this project's news, by name or by a path inside its repository (repeatable); replaces the attached projects")
	cmd.Flags().BoolVar(&noProjects, "no-projects", false, "clear the attached projects")
	cmd.Flags().StringVar(&name, "name", "", "label of another main of the same repository, such as review: the main gets only the news of the runners it spawns and of the projects --project attaches to it")
	cmd.Flags().BoolVar(&withTelegram, "telegram", false, "start the Telegram channel in a labelled Claude main too, which starts without it; run it in one main per bot")
	cmd.Flags().StringVar(&claudeConfig, "claude-config", "", "Claude config folder of the main, as a path or a name such as claude2 for ~/.claude2; a resumed session's own folder is taken without it")
	cmd.MarkFlagsMutuallyExclusive("project", "no-projects")
	cmd.Flags().BoolVar(&all, "all", false, "with list: list the mains of every owner")
	cmd.AddCommand(newMainNewsCommand())
	return cmd
}

// The shell gives printed launches their actual runtime PID, even when pasted
// into an interactive shell that forks commands. No credential is serialized.
const mainInteractiveShell = `case "$0" in /*) trap 'if [ -f "$0" ] && [ ! -L "$0" ] && [ ! -s "$0" ]; then /bin/rm -f -- "$0"; fi' EXIT;; esac; test -t 0 && test -t 1 || { echo 'main requires an interactive terminal on stdin and stdout' >&2; exit 1; }; unset CLAUDE_CODE_SESSION_ID HRK_MAIN_SESSION_ID; umask 077; export HRK_MAIN=$$; exec "$@"`

func runExtensionMain(cmd *cobra.Command, spec task.AgentSpec, args []string, run, resume bool, projects []string, none bool, name string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	owner := currentOwner(cmd)
	if name != "" {
		owner = task.LabelOwner(task.OwnerRoot(owner), name)
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	var session string
	if resume {
		var pane herdr.PaneSession
		if len(args) == 0 && os.Getenv("HERDR_PANE_ID") != "" {
			pane, _ = herdr.New().PaneAgentSession(cmd.Context(), os.Getenv("HERDR_PANE_ID"))
		}
		m, err := resolveMainResume(s, spec.Harness, owner, name != "", cwd, args, pane)
		if err != nil {
			return err
		}
		// The session's recorded owner, label included, even without --name.
		session, owner = m.Transcript, m.Owner
	}
	var binary string
	if run {
		binary, err = exec.LookPath(string(spec.Harness))
		if err != nil {
			return fmt.Errorf("%s is not on PATH; install and authenticate that runtime before hrk main --exec: %w", spec.Harness, err)
		}
		check := exec.CommandContext(cmd.Context(), "sh", "-c", "test -t 0 && test -t 1")
		check.Stdin, check.Stdout = os.Stdin, os.Stdout
		if err := check.Run(); err != nil {
			return errors.New("main requires an interactive terminal on stdin and stdout")
		}
	}
	// Claimed before the projects change, so a refused launch changes nothing.
	if err := claimLabel(s, owner, run); err != nil {
		return err
	}
	if err := attachProjects(cmd, owner, projects, none); err != nil {
		return err
	}
	extension, prompt, err := materializeMainAssets(s.Dir(), spec.Harness)
	if err != nil {
		return err
	}
	nonce := rand.Text()
	cleanup := func() {}
	if !resume {
		session, cleanup, err = reserveMainTranscript(s.Dir(), nonce)
		if err != nil {
			return err
		}
	}
	defer func() { cleanup() }()
	argv := harness.MainArgs(spec, extension, prompt, session)
	if !run {
		shown := []string{"sh", "-c", mainInteractiveShell, "hrk-main"}
		if !resume {
			shown[3] = session // shell exit trap owns only a new empty reservation
		}
		shown = append(shown, argv...)
		for i := range shown {
			shown[i] = harness.ShellQuote(shown[i])
		}
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "HRK_MAIN=1 %s=%s %s=%s %s=%s HRK_MAIN_INTERACTIVE=1 %s\n",
			runner.MainOwnerEnv, harness.ShellQuote(owner), mainNewsHarnessEnv, harness.ShellQuote(string(spec.Harness)),
			mainNewsNonceEnv, harness.ShellQuote(nonce), strings.Join(shown, " "))
		if err == nil {
			cleanup = func() {} // the printed command owns its reserved file
		}
		return err
	}
	env := slices.DeleteFunc(os.Environ(), func(e string) bool {
		key, _, _ := strings.Cut(e, "=")
		return key == "CLAUDE_CODE_SESSION_ID" || key == runner.MainSessionIDEnv
	})
	env = withEnv(env, "HRK_MAIN", strconv.Itoa(os.Getpid()))
	env = withEnv(env, runner.MainOwnerEnv, owner)
	env = withEnv(env, mainNewsHarnessEnv, string(spec.Harness))
	env = withEnv(env, mainNewsNonceEnv, nonce)
	env = withEnv(env, "HRK_MAIN_INTERACTIVE", "1")
	// Runtime atomic rewrites must keep private transcript permissions.
	oldMask := syscall.Umask(0o077)
	defer syscall.Umask(oldMask)
	if err := syscall.Exec(binary, argv, env); err != nil {
		return fmt.Errorf("start %s main: %w", spec.Harness, err)
	}
	return nil
}

func materializeMainAssets(dir string, selected task.Harness) (string, string, error) {
	bin, err := ownBinary()
	if err != nil {
		return "", "", err
	}
	asset, err := harness.MainExtension(bin, selected)
	if err != nil {
		return "", "", err
	}
	hash := sha256.New()
	_, _ = hash.Write(asset.Data)
	err = fs.WalkDir(skill.Files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := skill.Files.ReadFile(path)
		if err == nil {
			_, _ = fmt.Fprintf(hash, "%s\x00%s\x00", path, data)
		}
		return err
	})
	if err != nil {
		return "", "", err
	}
	root, err := filepath.Abs(filepath.Join(dir, "main-runtime", fmt.Sprintf("%x", hash.Sum(nil))))
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", "", err
	}
	unlock, err := fsutil.Lock(root)
	if err != nil {
		return "", "", err
	}
	defer unlock()
	prompt, err := skill.MaterializeMain(root)
	if err != nil {
		return "", "", err
	}
	extension := filepath.Join(root, asset.Name)
	return extension, prompt, fsutil.WriteFileAtomic(extension, asset.Data, 0o600)
}

// Reserve only an empty file; the runtime owns the session ID and header.
func reserveMainTranscript(dir, nonce string) (string, func(), error) {
	root, err := filepath.Abs(filepath.Join(dir, "main-transcripts"))
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, err
	}
	path := filepath.Join(root, nonce+".jsonl")
	created, err := fsutil.CreateExclusive(path, nil, 0o600)
	if err != nil {
		return "", nil, err
	}
	if !created {
		return "", nil, fmt.Errorf("main transcript path already exists: %s", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		if current, err := os.Lstat(path); err == nil && current.Size() == 0 && os.SameFile(info, current) {
			_ = os.Remove(path)
		}
	}
	if err := fsutil.SyncDir(root); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

// resolveMainResume picks the registered session hrk main --resume resumes.
// A session id, file or pane identity picks among the sessions of every
// label of owner's root, and with named a session of another label than
// owner's is refused. Without such a pick it takes the newest session of
// owner with named, else of the root, refusing with their list when several
// labels have sessions.
func resolveMainResume(s *state.Store, selected task.Harness, owner string, named bool, cwd string, args []string, pane herdr.PaneSession) (state.MainSession, error) {
	none := state.MainSession{}
	sessions, err := s.TypedMainSessions()
	if err != nil {
		return none, err
	}
	var eligible []state.MainSession
	for _, m := range sessions {
		if m.Harness == selected && m.Cwd == cwd && task.OwnerRoot(m.Owner) == task.OwnerRoot(owner) {
			eligible = append(eligible, m)
		}
	}
	ref, path, kind := "", "", ""
	if len(args) > 0 {
		ref = args[0]
		if ref == "" {
			return none, errors.New("main resume needs a non-empty session id or file")
		}
		path, err = filepath.Abs(ref)
		if err != nil {
			return none, err
		}
	} else if pane.Agent == string(selected) && (pane.Kind == "id" || pane.Kind == "path" && filepath.IsAbs(pane.Value)) {
		ref, path, kind = pane.Value, pane.Value, pane.Kind
	}
	var matches []state.MainSession
	if ref != "" {
		for _, m := range eligible {
			if (kind != "path" && m.ID == ref) || (kind != "id" && m.Transcript == path) {
				matches = append(matches, m)
			}
		}
		if len(matches) > 1 {
			return none, fmt.Errorf("ambiguous registered main session %q", ref)
		}
		if len(args) > 0 && len(matches) == 0 {
			return none, fmt.Errorf("main session %q is not registered for %s, owner %s and cwd %s", ref, selected, owner, cwd)
		}
		// The pane's own session is never swapped for another one.
		for _, m := range sessions {
			if len(matches) == 0 && m.Harness == selected && (kind != "path" && m.ID == ref || kind != "id" && m.Transcript == path) {
				return none, fmt.Errorf("this pane's %s session %s was started in %s and reports to %s; if that folder still exists, run hrk main --agent %s --resume there, or pass another session id", selected, m.ID, m.Cwd, m.Owner, selected)
			}
		}
	}
	if len(matches) == 1 && named && matches[0].Owner != owner {
		return none, fmt.Errorf("main session owner cannot change: session %s reports to %s; resume it without --name", matches[0].ID, matches[0].Owner)
	}
	if len(matches) == 0 {
		var labels []string
		for _, m := range eligible {
			if named && m.Owner != owner {
				continue
			}
			if _, label := task.SplitOwner(m.Owner); !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
			if len(matches) == 0 || m.UpdatedAt.After(matches[0].UpdatedAt) {
				matches = []state.MainSession{m}
			}
		}
		if len(labels) > 1 {
			return none, fmt.Errorf("registered %s main sessions of %s have several labels: %s; pass --name <label>, or the session id", selected, task.OwnerRoot(owner), labelList(labels))
		}
	}
	if len(matches) == 0 {
		return none, fmt.Errorf("no registered %s main session for owner %s and cwd %s", selected, owner, cwd)
	}
	m := matches[0]
	if _, err := harness.VerifyMainTranscript(harness.MainTranscriptTarget{Harness: m.Harness, ID: m.ID, File: m.Transcript, Cwd: m.Cwd}, nil); err != nil {
		return none, fmt.Errorf("cannot resume main session %s: %w", m.ID, err)
	}
	return m, nil
}

// claimLabel refuses to launch a labelled main while a main of that owner
// runs (see runningMain). With claim, it then records this process, which
// exec turns into the main. The check and the claim hold the owner's own
// lock, so of two launches at once the second sees the first. Callers claim
// once the launch checks passed and before the attached projects change, so
// a refused launch changes neither. An unlabelled owner keeps today's
// behaviour.
// shortcut: a printed launch (no --exec) records no process, so only its
// pi/omp lease shows it; have the printed shell record it if that matters.
func claimLabel(s *state.Store, owner string, claim bool) error {
	if _, label := task.SplitOwner(owner); label == "" {
		return nil
	}
	unlock, err := s.LockMainLive(owner)
	if err != nil {
		return err
	}
	defer unlock()
	if pid, err := runningMain(s, owner); err != nil {
		return err
	} else if pid != 0 {
		return fmt.Errorf("main %s is already running (pid %d); pick another --name", owner, pid)
	}
	if !claim {
		return nil
	}
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		return err
	}
	return s.RecordMainLive(owner, state.MainLive{PID: os.Getpid(), ProcessStart: start})
}

// runningMain is the PID of a main of owner that runs now, or 0: the one
// hrk main --exec recorded, or a pi or omp main whose delivery lease names a
// running process. A record of a process that is gone is
// ignored. It only reads.
func runningMain(s *state.Store, owner string) (int, error) {
	live, ok, err := s.ReadMainLive(owner)
	if err != nil {
		return 0, err
	}
	if ok {
		if alive, err := processAlive(live.PID, live.ProcessStart); err != nil || alive {
			return live.PID, err
		}
	}
	n, err := s.ReadMainNews(owner)
	if err != nil || n == nil || n.Lease == nil {
		return 0, err
	}
	if alive, err := processAlive(n.Lease.PID, n.Lease.ProcessStart); err != nil || alive {
		return n.Lease.PID, err
	}
	return 0, nil
}

// processAlive reports whether pid still runs as the process that started at
// start, so a reused PID does not count.
func processAlive(pid int, start string) (bool, error) {
	got, err := wait.ProcessStart(pid)
	return got != "" && got == start, err
}

// sameLabel refuses a --name that is not the label of the owner a resumed
// session was recorded with; an empty name keeps that label.
func sameLabel(recorded, name string) error {
	if _, label := task.SplitOwner(recorded); name != "" && name != label {
		return fmt.Errorf("main session owner cannot change: the session reports to %s; resume it without --name", recorded)
	}
	return nil
}

// labelList names labels sorted, the unlabelled main as (none).
func labelList(labels []string) string {
	out := make([]string, len(labels))
	for i, label := range labels {
		out[i] = cmp.Or(label, "(none)")
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// resumeID is the session id hrk main --resume resumes: args[0], else the
// Claude session herdr recorded for the pane, which pane returns, else the
// newest recorded main session whose transcript is in the current folder's
// Claude project folder, of label name when it is given.
func resumeID(args []string, pane func() string, name string) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}
	if id := pane(); id != "" {
		return id, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	s, err := openStore()
	if err != nil {
		return "", err
	}
	owner := ""
	if name != "" {
		owner = task.LabelOwner(runner.CallerOwner(context.Background(), cwd), name)
	}
	// Only Claude's registry: a damaged pi/omp one must not block a Claude resume.
	sessions, err := s.ClaudeMainSessions()
	if err != nil {
		return "", err
	}
	if id, err := newestMainSession(sessions, cwd, owner); id != "" || err != nil {
		return id, err
	}
	return "", fmt.Errorf("no main session of %s is recorded; pass its id: hrk main --exec --resume <session-id>", cmp.Or(owner, cwd))
}

// paneSession returns the Claude session herdr recorded for the pane hrk
// runs in, or "" outside herdr or when herdr cannot tell.
func paneSession(ctx context.Context) string {
	pane := os.Getenv("HERDR_PANE_ID")
	if pane == "" {
		return ""
	}
	id, _ := herdr.New().PaneClaudeSession(ctx, pane)
	return id
}

// newestMainSession returns the newest of sessions whose transcript lives in
// the Claude project folder of dir, of owner when it is not empty, or "".
// Without owner, sessions of several labels there are refused with their
// list.
func newestMainSession(sessions []state.MainSession, dir, owner string) (string, error) {
	name := claudeProjectDir(dir)
	id := ""
	var labels []string
	for _, m := range slices.Backward(sessions) {
		if m.Harness != "" || m.Transcript == "" || filepath.Base(filepath.Dir(m.Transcript)) != name || owner != "" && m.Owner != owner {
			continue
		}
		if id == "" {
			id = m.ID
		}
		if _, label := task.SplitOwner(m.Owner); !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	if len(labels) > 1 {
		return "", fmt.Errorf("main sessions of %s have several labels: %s; pass --name <label>, or the session id", dir, labelList(labels))
	}
	return id, nil
}

// claudeProjectDir is the name of the Claude project folder of dir: dir with
// every character but letters and digits turned into a dash.
func claudeProjectDir(dir string) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return '-'
	}, dir)
}

// mainClaudeConfig is the config folder a Claude main runs under, as
// CLAUDE_CONFIG_DIR takes it ("" for ~/.claude), and whether it replaces the
// environment's. explicit is --claude-config. The transcript of a resumed
// session, transcript or else the one recorded for id, names the folder that
// holds the session: it replaces the environment's, and an explicit folder
// that contradicts it is refused, since Claude would not find the session
// there.
func mainClaudeConfig(stderr io.Writer, s *state.Store, explicit, transcript, id string) (string, bool, error) {
	config, set := "", explicit != ""
	if set {
		var err error
		if config, err = runner.ClaudeConfigDir(explicit); err != nil {
			return "", false, err
		}
		config = defaultClaudeConfig(config)
	}
	if transcript == "" && id != "" {
		sessions, err := s.ClaudeMainSessions()
		if err != nil {
			return "", false, err
		}
		for _, m := range sessions {
			if m.ID == id {
				transcript = m.Transcript
			}
		}
		// A folder renamed since keeps the user's choice; any other error
		// is shown, never taken for a missing session.
		if _, err := os.Stat(transcript); missing(err) {
			transcript = ""
		} else if err != nil {
			return "", false, fmt.Errorf("main session %s: read its recorded transcript: %w", id, err)
		}
	}
	folder := claudeConfigOf(transcript)
	if folder == "" {
		return config, set, nil
	}
	recorded := defaultClaudeConfig(folder)
	if set {
		if !sameClaudeConfig(config, recorded) && !holdsTranscript(config, folder, transcript) {
			return "", false, fmt.Errorf("main session %s is recorded under %s, but --claude-config names %s, where Claude would not find it; drop --claude-config, or pass %s",
				id, folder, cmp.Or(config, "~/.claude"), folder)
		}
		return config, true, nil
	}
	// Always explicit, even when the shell matches: a printed command may be
	// pasted in another shell, and ~/.claude must run without the variable.
	if current := os.Getenv("CLAUDE_CONFIG_DIR"); current != "" {
		if abs, err := filepath.Abs(current); err != nil || !sameClaudeConfig(defaultClaudeConfig(abs), recorded) {
			fmt.Fprintf(stderr, "note: main session %s is recorded under %s, so Claude runs there instead of CLAUDE_CONFIG_DIR=%s\n", id, folder, current)
		}
	}
	return recorded, true, nil
}

// holdsTranscript reports whether the config folder config ("" for
// ~/.claude) holds the transcript recorded under folder, as when its projects
// folder links to the recorded one's.
func holdsTranscript(config, folder, transcript string) bool {
	rel, err := filepath.Rel(folder, transcript)
	if err != nil {
		return false
	}
	if config == "" {
		home, _ := os.UserHomeDir()
		config = filepath.Join(home, ".claude")
	}
	a, err := os.Stat(filepath.Join(config, rel))
	if err != nil {
		return false
	}
	b, err := os.Stat(transcript)
	return err == nil && os.SameFile(a, b)
}

// defaultClaudeConfig is dir as CLAUDE_CONFIG_DIR takes it: "" when it is
// ~/.claude, by file identity, so a symlinked home or a physical path counts.
func defaultClaudeConfig(dir string) string {
	if dir == "" || sameClaudeConfig(dir, "") {
		return ""
	}
	return dir
}

// claudeGetenv is getenv as the Claude main sees it: with set, its
// CLAUDE_CONFIG_DIR is config, where "" means ~/.claude.
func claudeGetenv(getenv func(string) string, config string, set bool) func(string) string {
	return func(key string) string {
		if set && key == "CLAUDE_CONFIG_DIR" {
			return config
		}
		return getenv(key)
	}
}

// sameClaudeConfig reports whether two CLAUDE_CONFIG_DIR values, "" for
// ~/.claude, name one folder, through a symlink too.
func sameClaudeConfig(a, b string) bool {
	if a == b {
		return true
	}
	home, _ := os.UserHomeDir()
	ia, err := os.Stat(cmp.Or(a, filepath.Join(home, ".claude")))
	if err != nil {
		return false
	}
	ib, err := os.Stat(cmp.Or(b, filepath.Join(home, ".claude")))
	return err == nil && os.SameFile(ia, ib)
}

// claudeConfigOf is the Claude config folder a transcript path
// <config>/projects/<project folder>/<id>.jsonl names, or "".
func claudeConfigOf(transcript string) string {
	projects := filepath.Dir(filepath.Dir(transcript))
	if !filepath.IsAbs(transcript) || filepath.Base(projects) != "projects" {
		return ""
	}
	return filepath.Dir(projects)
}

// attachProjects replaces the projects attached to the current folder's main
// session with projects, or clears them with none, and prints the attached
// ones whenever they changed or there are any.
func attachProjects(cmd *cobra.Command, owner string, projects []string, none bool) error {
	s, err := openStore()
	if err != nil {
		return err
	}
	names := s.MainProjects(owner)
	if none || len(projects) > 0 {
		if names, err = resolveProjects(s, projects); err != nil {
			return err
		}
		// A main without a cursor yet would start its first wait at the end
		// of the log, past the news the projects write from now on.
		if err := s.InitCursor(state.CursorName(owner)); err != nil {
			return err
		}
		if err := s.SetMainProjects(owner, names); err != nil {
			return err
		}
	} else if len(names) == 0 {
		return nil
	}
	list := "none"
	if len(names) > 0 {
		list = strings.Join(names, ", ")
	}
	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "attached projects: %s (hrk main --project replaces them, --no-projects clears them)\n", list)
	return err
}

// launchTranscript is the transcript path a resume named, to record before
// Claude starts: only a file that exists in a config folder's projects, so a
// mistyped or outdated path, or a copy elsewhere, keeps the recorded one.
func launchTranscript(path string) string {
	if path == "" || claudeConfigOf(path) == "" {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// recordMainLaunch lists the session of a main about to start, with its owner.
// An id that is not known yet (a resume by name) is left to the hooks. A
// resumed session keeps the owner its tasks already report to, whatever
// folder it is resumed from. transcript, the path a resume named, is
// recorded with it; "" keeps the one recorded before.
func recordMainLaunch(s *state.Store, sessionID, transcript, owner string) error {
	if recorded, err := s.LookupMainSessionOwner(sessionID); err != nil {
		return err
	} else if recorded != "" {
		owner = ""
	}
	return s.RecordMainTranscript(sessionID, transcript, owner)
}

// withEnv sets key in env, dropping earlier entries: exec does not dedupe,
// and a lookup would find an inherited empty value first.
func withEnv(env []string, key, val string) []string {
	env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, key+"=") })
	return append(env, key+"="+val)
}

// newAutoarmCommand is the main session's asynchronous Stop hook. It runs
// wait in the background after every turn of the main agent. On news it
// prints the lines and exits with install.NewsExit, which the hook turns into
// the 2 that wakes the agent; when nothing is running, or a newer hook takes
// its place, it exits quietly. Errors are swallowed on purpose: waking
// the agent with one would end in another Stop, and so another error, in a
// loop.
func newAutoarmCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "__autoarm",
		Hidden: true,
		Args:   cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			if runAutoarmHook(cmd) == "wake-requested" {
				os.Exit(install.NewsExit)
			}
		},
	}
}

func runAutoarmHook(cmd *cobra.Command) (reason string) {
	dir, err := stateDir()
	if err != nil {
		return "error"
	}
	event := state.Event{Type: "autoarm-exit"}
	defer func() {
		event.Summary = reason
		if reason == "wake-requested" && os.Getenv("CLAUDE_JOB_DIR") != "" {
			event.Summary = "wake-requested-background"
		}
		// Stop hooks run in every session. Diagnostics may append to existing
		// state without creating a state directory or triggering migration.
		_ = state.OpenForRead(dir).Append(event)
	}()
	payload, err := readHookPayload(cmd)
	if err != nil {
		return "error"
	}
	if claudeSessionUUID.MatchString(payload.SessionID) {
		event.SessionID = payload.SessionID
	}
	r, owner, pid, reason := trustedMain(cmd.Context(), dir, &payload)
	if reason != "" {
		return reason
	}
	event.Owner = owner
	if err := r.Store.RecordMainTranscript(payload.SessionID, payload.TranscriptPath, owner); err != nil {
		return "error"
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	// Give the hook time to record its own timeout before Claude kills it.
	ctx, cancel := context.WithTimeout(ctx, install.HookTimeout*time.Second-time.Minute)
	defer cancel()
	if pid == 0 {
		pid = hookClaude()
	}
	// Registered before the hook can take the cursor, so a yield request
	// that arrives once it holds the cursor always reaches the channel. A
	// Go process that did not register the signal ignores it.
	yield := make(chan os.Signal, 1)
	signal.Notify(yield, syscall.SIGUSR1)
	defer signal.Stop(yield)
	return autoarmHook(ctx, r, owner, cmd.ErrOrStderr(), yield, payload.TranscriptPath, pid)
}

// autoarmHook serves the main until it hands over to a newer hook that
// takes the lease. A request to hand over is only that: when no hook takes
// the lease, because the one that asked has died or given up, this hook
// serves again, so the main never ends without one. alive is the Claude
// process whileAlive watches.
func autoarmHook(ctx context.Context, r *runner.Runner, owner string, stderr io.Writer, yield <-chan os.Signal, transcript string, alive int) string {
	for {
		served, release := handoverContext(ctx)
		reason := autoarmServing(whileAlive(served, alive), r, owner, stderr, yield, transcript)
		release()
		if reason != "handed-over" || ctx.Err() != nil || leaseTaken(ctx, r.Store, owner) {
			return reason
		}
	}
}

// autoarmHandOverGrace is how long a hook that let the lease go waits for
// the hook that asked for it to take it.
var autoarmHandOverGrace = time.Second

// leaseTaken reports whether another process holds the lease of owner
// within autoarmHandOverGrace, the proof that a newer hook took over.
func leaseTaken(ctx context.Context, s *state.Store, owner string) bool {
	deadline := time.Now().Add(autoarmHandOverGrace)
	for {
		unlock, err := s.LockCursor(leaseName(owner), autoarmHolder)
		if err != nil {
			return true // held by another hook, or unusable: serving again would not help
		}
		unlock()
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return true
		case <-time.After(promptNewsLockPoll):
		}
	}
}

// errHandedOver ends a Stop hook that a newer one asked to take over.
var errHandedOver = errors.New("handed over to a newer hook")

// handoverContext is ctx ended with errHandedOver once the process gets
// SIGUSR2, which a newer Stop hook of the same main sends to take the lease.
// It is registered before the hook takes the lease, so the request always
// reaches it.
func handoverContext(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	asked := make(chan os.Signal, 1)
	signal.Notify(asked, syscall.SIGUSR2)
	go func() {
		select {
		case <-asked:
			cancel(errHandedOver)
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		signal.Stop(asked)
		cancel(nil)
	}
}

// hookPayload is what Claude hands a hook on stdin, as far as the kit's hooks
// read it.
type hookPayload struct {
	Cwd            string `json:"cwd"`
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Source         string `json:"source"` // SessionStart only: startup, resume, clear or compact
}

func readHookPayload(cmd *cobra.Command) (hookPayload, error) {
	var payload hookPayload
	err := json.NewDecoder(io.LimitReader(cmd.InOrStdin(), 1<<20)).Decode(&payload)
	if err == nil && payload.SessionID == "" {
		err = errors.New("hook payload has no session id")
	}
	return payload, err
}

// trustedMain is the check both Claude hooks of the main session share: the
// session that runs the hook must be the main session it claims to be. It
// returns the opened runner, the owner the session's news belongs to and the
// Claude process of the launch, or 0 when the session is only recorded. A
// non-empty reason says why the hook is not serving this session, and
// nothing else was touched. It fills in payload.Cwd when the payload had
// none.
func trustedMain(ctx context.Context, dir string, payload *hookPayload) (r *runner.Runner, owner string, pid int, reason string) {
	if runner.InsideRunner(os.Getenv, payload.SessionID, state.OpenForRead(dir)) || harness.MainUsesExtension(task.Harness(os.Getenv(mainNewsHarnessEnv))) {
		return nil, "", 0, "not-main"
	}
	store := state.OpenForRead(dir)
	pid = runner.MainProcessPID(os.Getenv, payload.SessionID, store)
	parked := ""
	if pid == 0 && (!runner.CanUseRecordedMain(os.Getenv, payload.SessionID, store) || !state.MainSessionListed(dir, payload.SessionID)) {
		// A main Claude parked as a background job runs under a new session id
		// and a daemon's environment, so none of the launch checks apply to
		// it: serve it as the same main when its session files say so.
		if parked = runner.ParkedMainOf(os.Getenv, payload.SessionID, store); parked == "" {
			return nil, "", 0, "not-main"
		}
	}
	if payload.Cwd == "" {
		payload.Cwd, _ = os.Getwd()
	}
	r, err := openRunner()
	if err != nil {
		return nil, "", 0, "error"
	}
	// Refresh restored sessions, preserving the owner their tasks report to.
	owner = r.Store.MainSessionOwner(payload.SessionID)
	if owner == "" && parked != "" {
		owner = r.Store.MainSessionOwner(parked)
	}
	if owner == "" && pid != 0 {
		owner = os.Getenv(runner.MainOwnerEnv)
	}
	if owner == "" {
		owner = runner.CallerOwner(ctx, payload.Cwd)
	}
	if owner == "" {
		return nil, "", 0, "no-owner"
	}
	if parked != "" {
		// Registered with the original's owner, so its news and its spawns
		// belong to the same main from now on.
		if err := r.Store.RecordParkedMain(payload.SessionID, payload.TranscriptPath, owner, parked); err != nil {
			return nil, "", 0, "error"
		}
	}
	return r, owner, pid, ""
}

// autoarmHolder names the hook in the cursor lock.
const autoarmHolder = "hook"

// hookClaude is the PID of the Claude process that runs the hook: the
// parent of the hook's shell, or 0 when it is not known.
func hookClaude() int {
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(os.Getppid())).Output()
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || pid <= 1 {
		return 0
	}
	return pid
}

// aliveEvery is how often whileAlive looks for its process.
var aliveEvery = 5 * time.Second

var errHookParentGone = errors.New("hook parent gone")

// whileAlive cancels ctx once process pid is gone, or once the hook's own
// shell is, which happens when Claude kills only the shell on its timeout. A
// hook that outlived either would otherwise hold the cursor lock, and swallow
// the news it can no longer deliver. A pid of 1 or less watches only the
// shell.
func whileAlive(ctx context.Context, pid int) context.Context {
	ctx, cancel := context.WithCancelCause(ctx)
	parent := os.Getppid()
	interval := aliveEvery
	go func() {
		defer cancel(nil)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if os.Getppid() != parent || (pid > 1 && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)) {
					cancel(errHookParentGone)
					return
				}
			}
		}
	}()
	return ctx
}

// How long autoarm stays off the cursor after it yielded it, for the prompt
// news hook to take it, and how long it then keeps retrying a lock that hook
// still holds.
var (
	autoarmYieldPause = 500 * time.Millisecond
	autoarmYieldRetry = 5 * time.Second
)

// autoarmIdlePoll is how often a hook sleeping until its next GC looks
// whether the event log grew, and how often the hook retries a cursor
// another wait holds.
var autoarmIdlePoll = 5 * time.Second

// autoarm waits across wait's own timeouts, offering news for a wake while
// leaving it pending for a foreground wait. It returns the reason it stopped.
func autoarm(ctx context.Context, r *runner.Runner, owner string, stderr io.Writer) string {
	return autoarmYielding(ctx, r, owner, stderr, nil)
}

// offerYielding is wait.Offer that a value on yield cuts short, reporting
// that it did. The quiet news Offer held back is dropped with it, and the
// cursor lock is released, but the saved cursor still stands before that
// news, so a later Offer finds what is left of it.
func offerYielding(ctx context.Context, r *runner.Runner, opts wait.Options, yield <-chan os.Signal) (res wait.Result, yielded bool, err error) {
	offerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	finished, joined := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(joined)
		select {
		case <-yield:
			yielded = true
			cancel()
		case <-finished:
		}
	}()
	res, err = wait.Offer(offerCtx, r, opts)
	close(finished)
	<-joined
	return res, yielded && err != nil && errors.Is(err, context.Canceled), err
}

// autoarmYielding is autoarm that gives the cursor up when asked on yield,
// pauses so the one who asked can take it, and then waits on from the cursor
// it left behind. The waiter therefore survives whatever happens to the turn
// the asker belongs to.
func autoarmYielding(ctx context.Context, r *runner.Runner, owner string, stderr io.Writer, yield <-chan os.Signal) string {
	return autoarmServing(ctx, r, owner, stderr, yield, "")
}

// autoarmServing is autoarmYielding for the main session whose transcript is
// given: it tells from that file whether the last wake it requested reached
// the session. An empty transcript path never proves that.
func autoarmServing(ctx context.Context, r *runner.Runner, owner string, stderr io.Writer, yield <-chan os.Signal, transcript string) string {
	attached := wait.AttachedProjects(r.Store, owner)
	watched := func(t *task.Task) bool {
		return t.Owner == owner || slices.ContainsFunc(attached, func(name string) bool { return task.ProjectOwner(name) == t.Owner })
	}
	// A folder that never spawned a task, with no project task either, has
	// no news, so skip wait and its cursor file.
	tasks, err := r.Store.List()
	if err != nil {
		return "error"
	}
	if !slices.ContainsFunc(tasks, watched) {
		return "no-news"
	}
	opts := wait.Options{Owner: owner, Holder: autoarmHolder}
	// Before the lock, so a turn end whose hook finds another wait holding
	// it still postpones the flush of quiet news.
	_ = wait.MarkActive(r.Store, opts)
	// One hook per owner serves the main: it alone offers news and closes
	// finished runners, and holds the lease while it runs. The newest one
	// takes the lease over, so an older hook has exited before this one
	// takes the cursor.
	before, _, err := wait.Offered(r.Store, opts)
	if err != nil {
		return "error"
	}
	lease, err := takeLease(ctx, r.Store, owner)
	switch {
	case ctx.Err() != nil:
		return autoarmContextReason(ctx)
	case errors.Is(err, state.ErrAlreadyWaiting):
		return "locked"
	case err != nil:
		return "error"
	}
	defer lease()
	// woke reports that another hook woke the main since this one read
	// before: its wake asks the main to fetch, which needs the cursor free,
	// and the turn it starts ends in a hook of its own.
	woke := func() (bool, error) {
		mark, standing, err := wait.Offered(r.Store, opts)
		return standing && mark.Offset != before.Offset, err
	}
	if woken, err := woke(); err != nil {
		return "error"
	} else if woken {
		return "wake-pending"
	}
	// After the lease, so the wake of the hook that held it is not taken
	// for one the main never received.
	if err := settleOffer(r.Store, opts, transcript); err != nil {
		return "error"
	}
	if before, _, err = wait.Offered(r.Store, opts); err != nil {
		return "error"
	}
	var retry, yieldedUntil time.Time
	var hookHeld bool
	for {
		// A hook of an earlier version may hold the cursor without the
		// lease, and wake the main before it lets go.
		if hookHeld {
			if woken, err := woke(); err != nil {
				return "error"
			} else if woken {
				return "wake-pending"
			}
		}
		// Read before the offer, so a line written while it returns idle
		// still counts as new for the GC sleep below.
		logEnd, err := r.Store.EventsEnd()
		if err != nil {
			return "error"
		}
		res, yielded, err := offerYielding(ctx, r, opts, yield)
		switch {
		case ctx.Err() != nil:
			return autoarmContextReason(ctx)
		case yielded:
			select {
			case <-ctx.Done():
				return autoarmContextReason(ctx)
			case <-time.After(autoarmYieldPause):
			}
			yieldedUntil = time.Now().Add(autoarmYieldRetry)
			continue
		case res.TimedOut || errors.Is(err, context.DeadlineExceeded):
			continue
		case errors.Is(err, state.ErrAlreadyWaiting):
			// A wait or the prompt hook reads the news; the lease stays
			// here, and the hook offers again once the cursor is free.
			// Right after a yield, the prompt hook takes it only briefly.
			var held *state.HeldError
			hookHeld = hookHeld || errors.As(err, &held) && held.Holder == autoarmHolder
			pause := autoarmIdlePoll
			if time.Now().Before(yieldedUntil) {
				pause = promptNewsLockPoll
			}
			select {
			case <-ctx.Done():
				return autoarmContextReason(ctx)
			case <-time.After(pause):
			}
			continue
		case err != nil:
			return "error"
		case res.Idle != "":
			// wait closes finished runners while it watches. With nothing
			// left to watch, the hook closes them on time itself.
			tasks, err := r.Store.List()
			if err != nil {
				return "error"
			}
			tasks = slices.DeleteFunc(tasks, func(t *task.Task) bool { return !watched(t) })
			due, ok := runner.NextGC(tasks, "", r.Config.KeepFor)
			if !ok {
				return "no-news"
			}
			// A runner gc skipped or could not close stays due, so the next
			// try waits at least GCRetry. A new line in the log, such as the
			// news of a runner started outside the main's turns, ends the
			// sleep early to be offered.
			grew := pollUntil(ctx, time.Now().Add(max(time.Until(due), time.Until(retry))), func() bool {
				end, err := r.Store.EventsEnd()
				return err != nil || end != logEnd
			})
			switch {
			case ctx.Err() != nil:
				return autoarmContextReason(ctx)
			case grew:
				continue
			}
			retry = time.Now().Add(runner.GCRetry)
			if _, err := r.GC(ctx, mainOwners(r.Store, owner), runner.GCAge, false, false); ctx.Err() != nil {
				return autoarmContextReason(ctx)
			} else if err != nil {
				return "error"
			}
		default:
			// The cursor stays for the fetch. The mark goes first, with the
			// transcript as it is now, so what the wake causes comes after it.
			// If the main then answers without fetching, the next turn end
			// finds the offer in the transcript and does not offer it again.
			mark := state.OfferedMark{Offset: res.OfferedTo, Transcript: transcript}
			if info, err := os.Stat(transcript); err == nil {
				mark.Size = info.Size()
			}
			if err := wait.MarkOffered(r.Store, opts, mark); err != nil {
				return "error"
			}
			if _, err := fmt.Fprintf(stderr, "herdr-runner-kit news\n%s\nRun hrk wait --all-news --timeout=2s in the foreground now. Relay the news lines returned by that command as is. %s\n",
				strings.Join(res.Lines, "\n"), offerToken(mark.Offset)); err != nil {
				_ = wait.ClearOffered(r.Store, opts)
				return "error"
			}
			return "wake-requested"
		}
	}
}

// takeLease takes the lock of the hook that serves owner. When another hook
// holds it, that hook is asked to hand over and exit, and the lock is
// retried until the kernel releases it, which also happens when that hook
// dies, or until ctx ends. A holder that is gone is waited for the same
// way: its process reads as exited while its other threads still hold the
// lock for some milliseconds. A live holder that cannot be asked, because it
// is not a Stop hook, keeps the lease unless it let go meanwhile, and the
// error says it is held. The lock is not the one hooks of earlier versions
// took only when idle, so such a hook never holds it.
func takeLease(ctx context.Context, s *state.Store, owner string) (func(), error) {
	name := leaseName(owner)
	asked := 0
	for {
		unlock, err := s.LockCursor(name, autoarmHolder)
		var held *state.HeldError
		if !errors.As(err, &held) {
			return unlock, err
		}
		// A holder that has not written its PID yet is asked once it has.
		if held.PID > 0 && held.PID != asked {
			if !handOverAutoarm(ctx, held.PID) && !processGone(held.PID) {
				return s.LockCursor(name, autoarmHolder)
			}
			asked = held.PID
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(promptNewsLockPoll):
		}
	}
}

// processGone reports whether pid has exited or is a zombie.
func processGone(pid int) bool {
	start, err := wait.ProcessStart(pid)
	return err == nil && start == ""
}

// leaseName names the lock of the hook that serves owner.
func leaseName(owner string) string { return state.CursorName(owner) + "-lease" }

// pollUntil checks stop every autoarmIdlePoll until deadline passes or ctx
// ends, and reports whether stop ended it.
func pollUntil(ctx context.Context, deadline time.Time, stop func() bool) bool {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	tick := time.NewTicker(autoarmIdlePoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-tick.C:
			if stop() {
				return true
			}
		}
	}
}

// offerToken marks the wake that offered the news up to log offset to, so the
// hook can find it in the transcript later. The closing parenthesis keeps
// offer 12 from matching offer 123.
func offerToken(to int64) string { return "(offer " + strconv.FormatInt(to, 10) + ")" }

// offerReceived reports whether the main session that writes transcript took
// in the wake of mark: the wake was printed for this transcript, and its token
// came after the position recorded then. A wake enqueued in the transcript of
// a session that has since exited does not count for a new one.
func offerReceived(mark state.OfferedMark, transcript string) bool {
	return mark.Transcript == transcript && transcriptHas(transcript, mark.Size, offerToken(mark.Offset))
}

// settleOffer keeps the mark of the last offer only while the main session
// took it in. A wake Claude never received (the transcript lacks its token)
// leaves nothing delivered, so its news is offered again; one it received and
// answered without fetching is not, which would end each text-only reply in
// another wake.
func settleOffer(s *state.Store, opts wait.Options, transcript string) error {
	mark, standing, err := wait.Offered(s, opts)
	if err != nil || !standing || offerReceived(mark, transcript) {
		return err
	}
	return wait.ClearOffered(s, opts)
}

// transcriptHas reports whether token appears in the file at path after byte
// offset from. A file that is shorter than from was replaced, so it is read
// whole.
func transcriptHas(path string, from int64, token string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || info.Size() < from {
		from = 0
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return false
	}
	// Chunks overlap by the token's length, so a token cut by a chunk edge is
	// still found.
	want := []byte(token)
	buf := make([]byte, 1<<20)
	var tail []byte
	for {
		n, err := f.Read(buf)
		chunk := append(tail, buf[:n]...)
		if bytes.Contains(chunk, want) {
			return true
		}
		if err != nil {
			return false
		}
		tail = slices.Clone(chunk[max(0, len(chunk)-len(want)+1):])
	}
}

func autoarmContextReason(ctx context.Context) string {
	switch context.Cause(ctx) {
	case errHookParentGone:
		return "parent-gone"
	case errHandedOver:
		return "handed-over"
	case context.DeadlineExceeded:
		return "timeout"
	default:
		return "interrupted"
	}
}

func newNotifyCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "__notify <event-json>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var ev state.Event
			if err := json.Unmarshal([]byte(args[0]), &ev); err != nil {
				return err
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			return r.SendNotification(context.Background(), ev)
		},
	}
}
