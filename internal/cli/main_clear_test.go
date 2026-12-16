package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

const clearedSessionID = "0b7c2f3e-5a41-4c8e-9d2b-6f1e8a7c3d90"

// clearedMainEnv sets up a main launched as launchID for a fresh owner, whose
// launch process is the parent of this test, as the Claude that runs a hook
// is the parent of its shell. It returns the store and the owner.
func clearedMainEnv(t *testing.T, launchID string) (*state.Store, string) {
	t.Helper()
	s := mainLaunchEnv(t)
	owner := t.TempDir()
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getppid()))
	t.Setenv(runner.MainSessionIDEnv, launchID)
	t.Setenv(runner.MainOwnerEnv, owner)
	t.Setenv(mainNewsHarnessEnv, "claude")
	if err := recordMainLaunch(s, launchID, "", owner); err != nil {
		t.Fatal(err)
	}
	return s, owner
}

func runMainClear(t *testing.T, id, source string) string {
	t.Helper()
	return runMainClearIn(t, id, source, "")
}

// runMainClearIn is runMainClear for a session writing transcript.
func runMainClearIn(t *testing.T, id, source, transcript string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"session_id": id, "cwd": t.TempDir(), "source": source, "transcript_path": transcript})
	if err != nil {
		t.Fatal(err)
	}
	cmd := newMainClearCommand()
	cmd.SetContext(t.Context())
	cmd.SetIn(strings.NewReader(string(body)))
	return runMainClearHook(cmd)
}

func TestClearHookKeepsTheMainRegistered(t *testing.T) {
	s, owner := clearedMainEnv(t, promptMainID)
	promptNewsSeed(t, s, owner)
	t.Setenv("CLAUDE_CODE_SESSION_ID", clearedSessionID)
	if _, reason := runPromptNews(t, clearedSessionID); reason != "not-main" {
		t.Fatalf("before the hook the cleared session is served: %s", reason)
	}
	if reason := runMainClear(t, clearedSessionID, "clear"); reason != "rebound" {
		t.Fatalf("clear hook = %s, want rebound", reason)
	}
	if got := s.MainSessionOwner(clearedSessionID); got != owner {
		t.Errorf("cleared session registered with owner %q, want %q", got, owner)
	}
	if got, isMain := runner.MainOwner(s, os.Getenv); !isMain || got != owner {
		t.Errorf("MainOwner = %q, %t; want %q, true", got, isMain, owner)
	}
	if out, reason := runPromptNews(t, clearedSessionID); reason != "delivered" || !strings.Contains(out, " stopped") {
		t.Fatalf("cleared main not served: reason %s, output %q", reason, out)
	}
	// A second /clear links to the launch id the environment still names.
	const again = "5e0d1c2b-3a49-4f8e-8c7d-6b5a4e3d2c1f"
	if reason := runMainClear(t, again, "clear"); reason != "rebound" {
		t.Fatalf("second clear = %s", reason)
	}
	if got := s.MainSessionOwner(again); got != owner {
		t.Errorf("second cleared session owner %q, want %q", got, owner)
	}
}

// In Claude the hook runs as Claude -> sh -> hrk, so the launch process is
// the grandparent of the hook, which hookClaude finds.
func TestClearHookAcceptsTheClaudeAboveTheHooksShell(t *testing.T) {
	s, owner := clearedMainEnv(t, promptMainID)
	claude := hookClaude()
	if claude == 0 || claude == os.Getppid() {
		t.Skip("this test has no grandparent process to stand for Claude")
	}
	t.Setenv("HRK_MAIN", strconv.Itoa(claude))
	if reason := runMainClear(t, clearedSessionID, "clear"); reason != "rebound" {
		t.Fatalf("clear hook = %s, want rebound", reason)
	}
	if got := s.MainSessionOwner(clearedSessionID); got != owner {
		t.Errorf("cleared session registered with owner %q, want %q", got, owner)
	}
}

// A cleared main may stay idle while other mains of its folder start; its
// session must not fall out of main-sessions, or its link stops counting.
func TestClearedMainOutlivesTheFoldersRetention(t *testing.T) {
	s, owner := clearedMainEnv(t, promptMainID)
	folder := filepath.Join(t.TempDir(), "project")
	if reason := runMainClearIn(t, clearedSessionID, "clear", filepath.Join(folder, clearedSessionID+".jsonl")); reason != "rebound" {
		t.Fatalf("clear hook = %s, want rebound", reason)
	}
	// Later mains of the same owner fill the cleared session's own retention
	// group, folder and owner; only the pin keeps it.
	for i := range 6 {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		if err := s.RecordMainTranscript(id, filepath.Join(folder, id+".jsonl"), owner); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", clearedSessionID)
	if got, isMain := runner.MainOwner(s, os.Getenv); !isMain || got != owner {
		t.Fatalf("MainOwner after the folder's retention = %q, %t; want %q, true", got, isMain, owner)
	}
}

// parentOf is the parent pid of pid, or 0.
func parentOf(pid int) int {
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	ppid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return ppid
}

func TestClearHookRefusesWhatIsNoMain(t *testing.T) {
	for name, tc := range map[string]struct {
		source string
		env    func(t *testing.T)
		want   string
	}{
		"not a clear":       {"startup", func(*testing.T) {}, "not-clear"},
		"a runner":          {"clear", func(t *testing.T) { t.Setenv("HRK_TASK", "t1") }, "not-main"},
		"an exited launch":  {"clear", func(t *testing.T) { t.Setenv("HRK_MAIN", exitedPID(t)) }, "not-main"},
		"no launch process": {"clear", func(t *testing.T) { t.Setenv("HRK_MAIN", "") }, "not-main"},
		// The launch is an ancestor of the hook but not the Claude running it,
		// as for a Claude started from the main's shell.
		"another claude": {"clear", func(t *testing.T) { t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid())) }, "not-main"},
		// The launch is above the Claude that runs the hook, as for a Claude
		// started from the main's shell, whose hook runs as Claude -> sh -> hrk.
		"a claude below the main": {"clear", func(t *testing.T) {
			above := parentOf(hookClaude())
			if above <= 1 {
				t.Skip("no great-grandparent process")
			}
			t.Setenv("HRK_MAIN", strconv.Itoa(above))
		}, "not-main"},
		"no launch id": {"clear", func(t *testing.T) { t.Setenv(runner.MainSessionIDEnv, "") }, "not-main"},
		"a pi main":    {"clear", func(t *testing.T) { t.Setenv(mainNewsHarnessEnv, "pi") }, "not-main"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := clearedMainEnv(t, promptMainID)
			tc.env(t)
			if reason := runMainClear(t, clearedSessionID, tc.source); reason != tc.want {
				t.Fatalf("clear hook = %s, want %s", reason, tc.want)
			}
			if s.IsMainSession(clearedSessionID) {
				t.Fatal("the refused session was registered as a main")
			}
			if name == "no launch id" {
				return // the launch checks already accept any session id of that launch
			}
			t.Setenv("CLAUDE_CODE_SESSION_ID", clearedSessionID)
			t.Setenv("HRK_TASK", "")
			if _, isMain := runner.MainOwner(s, os.Getenv); isMain {
				t.Fatal("the refused session passes as a main")
			}
		})
	}
}
