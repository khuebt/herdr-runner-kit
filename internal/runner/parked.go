package runner

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// claudeSessionFile is the part of Claude's ~/.claude*/sessions/<pid>.json
// the link between a main and the background job it was parked as reads.
type claudeSessionFile struct {
	SessionID   string `json:"sessionId"`
	Kind        string `json:"kind"`
	JobID       string `json:"jobId"`
	ParkedJobID string `json:"parkedJobId"`
}

// ParkedMainOf returns the session id of the main that sessionID was parked
// from, or "" when it is not such a job.
//
// Claude parks a main as a background job: a new session in a "claude
// bg-spare" process that the per-config Claude daemon forked in advance. The
// spare has the environment of the session that started the daemon, so
// HRK_MAIN, HRK_MAIN_SESSION_ID and HRK_MAIN_OWNER inside a job name that
// session, not the main that was parked, and say nothing about the job. They
// are never read here. The link comes from Claude's own session files, and
// from the link recorded the first time the job was served.
//
// The job's own session file must say kind "bg" with a jobId, and
// CLAUDE_JOB_DIR, when set, must name that job. One of these then holds:
//
//   - the session file of the original names that jobId as parkedJobId, and
//     the original is a listed main (hrk main --exec lists its session before
//     it starts Claude, so a main parked before its first turn is listed);
//   - the job was linked by an earlier hook (RecordParkedMain), CLAUDE_JOB_DIR
//     is set, and the job's file still matches it. This holds after the
//     original exited and Claude removed its session file.
//
// A job whose original exited before any hook served it cannot be linked:
// nothing but the environment is left to tie it to a main, and that would
// also serve every other job of the daemon. Its main has to be restarted with
// hrk main --exec --resume.
func ParkedMainOf(getenv func(string) string, sessionID string, s *state.Store) string {
	if sessionID == "" {
		return ""
	}
	files := readClaudeSessions(claudeSessionsDir(getenv))
	jobID := ""
	for _, f := range files {
		if f.Kind == "bg" && f.SessionID == sessionID {
			jobID = f.JobID
		}
	}
	if jobID == "" {
		return ""
	}
	jobDir := getenv("CLAUDE_JOB_DIR")
	if jobDir != "" && filepath.Base(jobDir) != jobID {
		return ""
	}
	for _, f := range files {
		if f.ParkedJobID == jobID && f.SessionID != "" && f.SessionID != sessionID && s.IsMainSession(f.SessionID) {
			return f.SessionID
		}
	}
	if jobDir == "" {
		return ""
	}
	return s.MainSessionParkedFrom(sessionID)
}

// InsideRunner reports whether the process runs in a runner's agent. HRK_TASK
// says so, except in a background job of Claude's daemon: a daemon a runner
// started hands its spares that runner's HRK_TASK, so a main parked into it
// carries one. A job that ParkedMainOf links to a main is that main, not a
// runner; a parked runner never is, because its original is no listed main.
func InsideRunner(getenv func(string) string, sessionID string, s *state.Store) bool {
	return getenv("HRK_TASK") != "" && ParkedMainOf(getenv, sessionID, s) == ""
}

func (r *Runner) insideRunner() bool {
	return InsideRunner(r.Getenv, r.Getenv("CLAUDE_CODE_SESSION_ID"), r.Store)
}

// claudeSessionsDir is the sessions folder of the Claude config the process
// runs under: CLAUDE_CONFIG_DIR, or the folder CLAUDE_JOB_DIR sits in, or
// ~/.claude.
func claudeSessionsDir(getenv func(string) string) string {
	if dir := getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "sessions")
	}
	if dir := getenv("CLAUDE_JOB_DIR"); dir != "" && filepath.Base(filepath.Dir(dir)) == "jobs" {
		return filepath.Join(filepath.Dir(filepath.Dir(dir)), "sessions")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "sessions")
}

func readClaudeSessions(dir string) []claudeSessionFile {
	if dir == "" {
		return nil
	}
	names, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var out []claudeSessionFile
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		var f claudeSessionFile
		if json.Unmarshal(data, &f) == nil {
			out = append(out, f)
		}
	}
	return out
}
