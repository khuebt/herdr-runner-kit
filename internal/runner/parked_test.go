package runner

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

const (
	parkedOriginal = "12afa9d7-6d7f-4ad9-b57e-58aabf247132"
	parkedJob      = "6331f796-b294-4673-8360-f85175ee56ac"
)

func writeSessionFile(t *testing.T, cfg string, pid int, body string) {
	t.Helper()
	dir := filepath.Join(cfg, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(pid)+".json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestParkedMainOf(t *testing.T) {
	jobDir := func(cfg string) string { return filepath.Join(cfg, "jobs", "6331f796") }
	const (
		original = `{"sessionId":"` + parkedOriginal + `","kind":"interactive","parkedJobId":"6331f796"}`
		job      = `{"sessionId":"` + parkedJob + `","kind":"bg","jobId":"6331f796"}`
	)
	// What a job inherits is the environment of the session that started
	// Claude's daemon, whichever main it parked.
	daemon := func(cfg string) map[string]string {
		return map[string]string{MainSessionIDEnv: "daemon-starter", MainOwnerEnv: "/work/other", "HRK_MAIN": "1", "CLAUDE_JOB_DIR": jobDir(cfg)}
	}
	for name, tc := range map[string]struct {
		files  []string // the original's file, then the job's
		listed bool     // the original is a registered main
		linked bool     // the job was recorded as parked from the original
		vars   func(cfg string) map[string]string
		id     string
		want   string
	}{
		"original listed":                                 {files: []string{original, job}, listed: true, id: parkedJob, want: parkedOriginal},
		"original listed, daemon environment":             {files: []string{original, job}, listed: true, vars: daemon, id: parkedJob, want: parkedOriginal},
		"original unlisted":                               {files: []string{original, job}, vars: daemon, id: parkedJob},
		"original removed, link recorded":                 {files: []string{"", job}, linked: true, vars: daemon, id: parkedJob, want: parkedOriginal},
		"original removed, link without job folder":       {files: []string{"", job}, linked: true, id: parkedJob},
		"original removed, no link, daemon environment":   {files: []string{"", job}, vars: daemon, id: parkedJob},
		"original removed, nothing but the daemon's main": {files: []string{"", job}, listed: true, vars: daemon, id: parkedJob},
		"original still running its own session":          {files: []string{`{"sessionId":"` + parkedOriginal + `","kind":"interactive"}`, job}, listed: true, vars: daemon, id: parkedJob},
		"original parked another job":                     {files: []string{`{"sessionId":"` + parkedOriginal + `","kind":"interactive","parkedJobId":"deadbeef"}`, job}, listed: true, vars: daemon, id: parkedJob},
		"link of a job folder of another job": {files: []string{"", job}, linked: true, id: parkedJob, vars: func(cfg string) map[string]string {
			return map[string]string{"CLAUDE_JOB_DIR": filepath.Join(cfg, "jobs", "deadbeef")}
		}},
		"job folder of another job": {files: []string{original, job}, listed: true, id: parkedJob, vars: func(cfg string) map[string]string {
			return map[string]string{"CLAUDE_JOB_DIR": filepath.Join(cfg, "jobs", "deadbeef")}
		}},
		"the original itself":                    {files: []string{original, job}, listed: true, id: parkedOriginal},
		"unrelated session":                      {files: []string{original, job}, listed: true, vars: daemon, id: "00000000-0000-4000-8000-000000000000"},
		"job that has no session file":           {files: []string{original}, listed: true, vars: daemon, id: parkedJob},
		"no session":                             {files: []string{original, job}, listed: true, id: ""},
		"job file of kind other than bg":         {files: []string{original, `{"sessionId":"` + parkedJob + `","kind":"interactive","jobId":"6331f796"}`}, listed: true, id: parkedJob},
		"unreadable file next to the right ones": {files: []string{original, job, "not json"}, listed: true, id: parkedJob, want: parkedOriginal},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := t.TempDir()
			for i, body := range tc.files {
				if body != "" {
					writeSessionFile(t, cfg, i+1, body)
				}
			}
			store, err := state.Open(filepath.Join(t.TempDir(), "state"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.listed {
				if err := store.RecordMainSession(parkedOriginal); err != nil {
					t.Fatal(err)
				}
			}
			if tc.linked {
				if err := store.RecordParkedMain(parkedJob, "", "/work/app", parkedOriginal); err != nil {
					t.Fatal(err)
				}
			}
			getenv := map[string]string{"CLAUDE_CONFIG_DIR": cfg}
			if tc.vars != nil {
				for k, v := range tc.vars(cfg) {
					getenv[k] = v
				}
			}
			if got := ParkedMainOf(func(k string) string { return getenv[k] }, tc.id, store); got != tc.want {
				t.Errorf("ParkedMainOf = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSpawnWarnsInASessionThatIsNoMain(t *testing.T) {
	for name, tc := range map[string]struct {
		vars map[string]string
		main bool
		want bool
	}{
		"claude session, not registered": {vars: map[string]string{"CLAUDE_CODE_SESSION_ID": "s1"}, want: true},
		"claude session, registered":     {vars: map[string]string{"CLAUDE_CODE_SESSION_ID": "s1"}, main: true},
		"plain terminal":                 {},
		"extension main":                 {vars: map[string]string{"CLAUDE_CODE_SESSION_ID": "s1", MainHarnessEnv: "pi"}},
	} {
		t.Run(name, func(t *testing.T) {
			r, _, e := newTestRunner(t)
			for k, v := range tc.vars {
				e[k] = v
			}
			if tc.main {
				if err := r.Store.RecordMainTranscript("s1", "", plainDir(t)); err != nil {
					t.Fatal(err)
				}
			}
			var warnings []string
			spawnStarting(t, r, SpawnOptions{Kind: "research", Prompt: "x", Cwd: plainDir(t), Warn: func(s string) { warnings = append(warnings, s) }})
			if tc.want != (len(warnings) == 1) {
				t.Fatalf("warnings = %v, want a warning: %t", warnings, tc.want)
			}
			if tc.want && (!strings.Contains(warnings[0], "will not reach it") || !strings.Contains(warnings[0], "hrk main --exec --resume") || !strings.Contains(warnings[0], "hrk wait")) {
				t.Errorf("warning does not say what to do: %q", warnings[0])
			}
		})
	}
}

func TestSpawnWarnsWhoeverTheTaskReportsTo(t *testing.T) {
	r, _, e := newTestRunner(t)
	e["CLAUDE_CODE_SESSION_ID"] = "s1"
	repo := gitRepo(t)
	if _, err := r.Store.ReserveProject("demo-app", repo); err != nil {
		t.Fatal(err)
	}
	if err := r.Store.CommitProject("demo-app"); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]SpawnOptions{
		"project folder": {Cwd: repo},
		"project owner":  {Cwd: plainDir(t), Owner: "project:demo-app"},
		"folder owner":   {Cwd: plainDir(t), Owner: repo},
	} {
		t.Run(name, func(t *testing.T) {
			var warnings []string
			o.Kind, o.Prompt = "research", "x"
			o.Warn = func(s string) { warnings = append(warnings, s) }
			spawnStarting(t, r, o)
			if len(warnings) != 1 || !strings.Contains(warnings[0], "will not reach it") {
				t.Errorf("warnings = %q", warnings)
			}
		})
	}
	if err := r.Store.RecordMainTranscript("s1", "", repo); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	spawnStarting(t, r, SpawnOptions{Kind: "research", Prompt: "x", Cwd: repo, Warn: func(s string) { warnings = append(warnings, s) }})
	if len(warnings) != 0 {
		t.Errorf("a registered main was warned: %q", warnings)
	}
}

// A daemon a runner started gives every spare that runner's HRK_TASK. Spawn
// refuses a runner, and takes a main parked into such a daemon.
func TestSpawnInAParkedMainOfARunnersDaemon(t *testing.T) {
	r, _, e := newTestRunner(t)
	cfg := e["CLAUDE_CONFIG_DIR"]
	writeSessionFile(t, cfg, 1, `{"sessionId":"`+parkedOriginal+`","kind":"interactive","parkedJobId":"6331f796"}`)
	writeSessionFile(t, cfg, 2, `{"sessionId":"`+parkedJob+`","kind":"bg","jobId":"6331f796"}`)
	e["HRK_TASK"], e["CLAUDE_CODE_SESSION_ID"] = "t2278", parkedJob
	e["CLAUDE_JOB_DIR"] = filepath.Join(cfg, "jobs", "6331f796")
	opts := SpawnOptions{Kind: "research", Prompt: "x", Cwd: plainDir(t)}
	if _, err := r.Spawn(t.Context(), opts); !errors.Is(err, ErrInsideRunner) {
		t.Fatalf("a parked runner spawned: %v", err)
	}
	if err := r.Store.RecordMainTranscript(parkedOriginal, "", "/work/app"); err != nil {
		t.Fatal(err)
	}
	tk, err := r.Spawn(t.Context(), opts)
	if err != nil {
		t.Fatalf("a parked main was refused as a runner: %v", err)
	}
	if tk.Owner != "/work/app" {
		t.Errorf("owner = %q, want /work/app", tk.Owner)
	}
}
