package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/khuebt/herdr-runner-kit/internal/task"
)

const typedMainSessionsFile = "main-sessions.json"

type mainSessionRecords struct {
	Version  int           `json:"version"`
	Sessions []MainSession `json:"sessions"`
}

// ReadMainSessions merges the legacy and typed projections without hiding
// an error of either: the records of the one that could be read are
// returned with the error.
func (s *Store) ReadMainSessions() ([]MainSession, error) {
	legacy, lerr := readMainSessionsFile(s.mainSessionsPath())
	typed, err := s.TypedMainSessions()
	return append(legacy, typed...), errors.Join(lerr, err)
}

// TypedMainSessions reads the versioned companion to the legacy Claude TSV.
// Missing metadata is empty; invalid metadata is an error, never a resume fallback.
func (s *Store) TypedMainSessions() ([]MainSession, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, typedMainSessionsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read typed main sessions: %w", err)
	}
	var records mainSessionRecords
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("decode typed main sessions: %w", err)
	}
	if records.Version != 1 || records.Sessions == nil || len(records.Sessions) > mainSessionsMax {
		return nil, fmt.Errorf("invalid typed main sessions version or records")
	}
	seen := map[struct{ harness, id string }]bool{}
	for _, m := range records.Sessions {
		if err := validateMainSession(m); err != nil {
			return nil, err
		}
		key := struct{ harness, id string }{string(m.Harness), m.ID}
		if seen[key] {
			return nil, fmt.Errorf("duplicate typed main session identity")
		}
		seen[key] = true
	}
	return records.Sessions, nil
}

// RecordTypedMainSession upserts one harness-scoped identity under an atomic
// file lock. The original owner is fixed; the session manager supplies Cwd and
// Transcript. No transcript read is required, so missing session files stay known.
func (s *Store) RecordTypedMainSession(m MainSession) error {
	m.UpdatedAt = s.now().UTC()
	if err := validateMainSession(m); err != nil {
		return err
	}
	cwd, err := filepath.EvalSymlinks(m.Cwd)
	if err != nil {
		return fmt.Errorf("canonical main session cwd: %w", err)
	}
	m.Cwd = cwd
	if err := validateMainSession(m); err != nil {
		return err
	}
	unlock, err := s.Lock(typedMainSessionsFile)
	if err != nil {
		return err
	}
	defer unlock()
	sessions, err := s.TypedMainSessions()
	if err != nil {
		return err
	}
	for i, old := range sessions {
		if old.Harness == m.Harness && old.ID == m.ID {
			if old.Owner != m.Owner {
				return fmt.Errorf("main session owner cannot change")
			}
			sessions = slices.Delete(sessions, i, i+1)
			break
		}
	}
	sessions = append(sessions, m)
	groups := map[struct{ harness, owner, cwd string }]int{}
	kept := make([]MainSession, 0, min(len(sessions), mainSessionsMax))
	for _, session := range slices.Backward(sessions) {
		key := struct{ harness, owner, cwd string }{string(session.Harness), session.Owner, session.Cwd}
		if groups[key] < mainSessionsPerFolder {
			groups[key]++
			kept = append(kept, session)
			if len(kept) == mainSessionsMax {
				break
			}
		}
	}
	slices.Reverse(kept)
	data, err := json.Marshal(mainSessionRecords{Version: 1, Sessions: kept})
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.dir, typedMainSessionsFile), data)
}

func validateMainSession(m MainSession) error {
	if !slices.Contains(task.Harnesses(), m.Harness) {
		return fmt.Errorf("invalid main session harness")
	}
	for _, value := range []string{m.ID, m.Transcript, m.Owner, m.Cwd, m.PaneID} {
		if !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
			return fmt.Errorf("invalid characters in main session metadata")
		}
	}
	if strings.TrimSpace(m.ID) == "" || m.UpdatedAt.IsZero() {
		return fmt.Errorf("main session needs an id and updatedAt")
	}
	for _, path := range []string{m.Transcript, m.Cwd} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return fmt.Errorf("main session paths must be clean and absolute")
		}
	}
	if task.IsProjectOwner(m.Owner) {
		if err := CheckProjectName(strings.TrimPrefix(m.Owner, task.ProjectOwner(""))); err != nil {
			return err
		}
	} else if root := task.OwnerRoot(m.Owner); !filepath.IsAbs(root) || filepath.Clean(root) != root {
		// A labelled owner splits only on a valid label, so the root is checked.
		return fmt.Errorf("main session owner must be an absolute path, <label>@<absolute path>, or project owner")
	}
	return nil
}

// MainLive is the process a main session runs as, recorded by hrk main
// --exec, which keeps its PID through exec, so a later launch of the same
// owner can tell whether that main still runs. ProcessStart guards against
// PID reuse. Harness is the main's harness, and SessionID the session it
// started, when known; a record written before they were kept has none.
type MainLive struct {
	PID          int          `json:"pid"`
	ProcessStart string       `json:"processStart"`
	Harness      task.Harness `json:"harness,omitempty"`
	SessionID    string       `json:"sessionId,omitempty"`
}

// pinLiveMainSessions adds the session ids the live records name to pinned,
// so pruning keeps a running main listed however many sessions of its folder
// start meanwhile. A record of an exited main pins its session until that
// owner's next launch replaces it.
func (s *Store) pinLiveMainSessions(pinned map[string]bool) {
	names, _ := filepath.Glob(filepath.Join(s.dir, "main-live-*.json"))
	for _, name := range names {
		var live MainLive
		if data, err := os.ReadFile(name); err == nil && json.Unmarshal(data, &live) == nil && live.SessionID != "" {
			pinned[live.SessionID] = true
		}
	}
}

func (s *Store) mainLivePath(owner string) string {
	return filepath.Join(s.dir, "main-live-"+CursorName(owner)+".json")
}

// LockMainLive takes the lock that serialises the check and the claim of
// owner's main, apart from the owner's cursor, blocking until it is free.
func (s *Store) LockMainLive(owner string) (func(), error) {
	return s.Lock("main-live-" + CursorName(owner))
}

// RecordMainLive records the process of the main session of owner,
// replacing the record of an earlier launch. Hold LockMainLive.
func (s *Store) RecordMainLive(owner string, live MainLive) error {
	data, err := json.Marshal(live)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.mainLivePath(owner), data); err != nil {
		return fmt.Errorf("record the running main of %s: %w", owner, err)
	}
	return nil
}

// ReadMainLive returns the process recorded for the main session of owner,
// and false when none is. A record that cannot be read is an error, never
// taken for none.
func (s *Store) ReadMainLive(owner string) (MainLive, bool, error) {
	var live MainLive
	data, err := os.ReadFile(s.mainLivePath(owner))
	if errors.Is(err, fs.ErrNotExist) {
		return live, false, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &live)
	}
	if err == nil && (live.PID <= 0 || live.ProcessStart == "") {
		err = errors.New("no pid or process start")
	}
	if err != nil {
		return MainLive{}, false, fmt.Errorf("read the running main of %s from %s: %w", owner, s.mainLivePath(owner), err)
	}
	return live, true, nil
}
