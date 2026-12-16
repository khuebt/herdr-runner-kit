package state

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// ErrAlreadyWaiting is returned when another wait holds the cursor.
var ErrAlreadyWaiting = errors.New("already waiting")

// HeldError is LockCursor's error when another process holds the lock. It
// wraps ErrAlreadyWaiting and names the holder written in the lock file;
// Holder is empty when the file names none, as with an older binary.
type HeldError struct {
	Holder string
	PID    int
}

func (e *HeldError) Error() string {
	if e.Holder == "" {
		return ErrAlreadyWaiting.Error()
	}
	return fmt.Sprintf("%s: held by %s (pid %d)", ErrAlreadyWaiting, e.Holder, e.PID)
}

func (e *HeldError) Unwrap() error { return ErrAlreadyWaiting }

// CursorName returns the default cursor name for a main session's owner, so
// main sessions in different repositories never share a cursor.
func CursorName(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return hex.EncodeToString(sum[:6])
}

func (s *Store) cursorPath(name string) string {
	return filepath.Join(s.dir, "cursor-"+name)
}

// offeredPath is the file holding how far the news of a cursor was offered.
func (s *Store) offeredPath(name string) string {
	return filepath.Join(s.dir, "offered-"+name)
}

// Cursor returns the saved event log offset of a watcher. ok is false when
// the watcher has never saved one.
func (s *Store) Cursor(name string) (offset int64, ok bool, err error) {
	data, err := os.ReadFile(s.cursorPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read cursor: %w", err)
	}
	offset, err = strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("parse cursor %s: %w", name, err)
	}
	return offset, true, nil
}

// SaveCursor stores a watcher's event log offset.
func (s *Store) SaveCursor(name string, offset int64) error {
	return writeFileAtomic(s.cursorPath(name), []byte(strconv.FormatInt(offset, 10)+"\n"))
}

// OfferedMark says how far the news after a watcher's cursor was offered for
// a wake without being delivered, and where the offer went, so a later hook
// can tell whether it reached the main session.
type OfferedMark struct {
	// Offset is the event log offset the offered news ends at.
	Offset int64 `json:"offset"`
	// Transcript is the main session's transcript when the offer was printed,
	// and Size how long it was then; whatever the offer caused comes after.
	Transcript string `json:"transcript,omitempty"`
	Size       int64  `json:"size,omitempty"`
}

// Offered returns the mark of the last offer of a watcher. The cursor stays
// where it was, so a fetch still delivers the offered news; the mark only
// keeps the same news from being offered again. ok is false when there is
// none.
func (s *Store) Offered(name string) (mark OfferedMark, ok bool, err error) {
	data, err := os.ReadFile(s.offeredPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return OfferedMark{}, false, nil
	}
	if err != nil {
		return OfferedMark{}, false, fmt.Errorf("read offered mark %s: %w", name, err)
	}
	if err := json.Unmarshal(data, &mark); err != nil {
		return OfferedMark{}, false, fmt.Errorf("parse offered mark %s: %w", name, err)
	}
	return mark, true, nil
}

// SaveOffered stores the mark of a watcher's last offer.
func (s *Store) SaveOffered(name string, mark OfferedMark) error {
	data, err := json.Marshal(mark)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.offeredPath(name), append(data, '\n'))
}

// ClearOffered forgets the last offer of a watcher, so its news is offered
// again.
func (s *Store) ClearOffered(name string) error {
	if err := os.Remove(s.offeredPath(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// InitCursor saves the current end of the log as the cursor of a watcher
// that has none yet. spawn calls it before writing the task's first event, so
// a main session's first wait sees everything its tasks report.
// The cursor is created only if absent, so an initialiser that loses a race
// never rewinds a cursor a delivery has already moved.
func (s *Store) InitCursor(name string) error {
	if _, ok, err := s.Cursor(name); err != nil || ok {
		return err
	}
	end, err := s.EventsEnd()
	if err != nil {
		return err
	}
	initCursorRace()
	path := s.cursorPath(name)
	if _, err := fsutil.CreateExclusive(path, []byte(strconv.FormatInt(end, 10)+"\n"), filePerm); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// initCursorRace runs between InitCursor's look and its write; tests use it
// to move the cursor in between.
var initCursorRace = func() {}

// EventsEnd returns the size of the event log.
func (s *Store) EventsEnd() (int64, error) {
	info, err := os.Stat(s.EventsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// LockCursor takes the watcher's lock without blocking and writes holder and
// this process's PID into the lock file. When another process holds it, it
// returns a *HeldError naming that holder, which wraps ErrAlreadyWaiting.
func (s *Store) LockCursor(name, holder string) (func(), error) {
	f, err := os.OpenFile(s.cursorPath(name)+".lock", os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, fmt.Errorf("open cursor lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			// ponytail: a holder that has not written yet reads as unnamed.
			held := &HeldError{}
			held.Holder, held.PID = s.CursorHolder(name)
			return nil, held
		}
		return nil, fmt.Errorf("lock cursor: %w", err)
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(holder+" "+strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// CursorHolder returns the holder and PID the watcher's lock file names: the
// process that holds the lock, or held it last. It only reads the file, so it
// never makes a hook that wants the lock find it taken.
func (s *Store) CursorHolder(name string) (holder string, pid int) {
	data, err := os.ReadFile(s.cursorPath(name) + ".lock")
	if err != nil {
		return "", 0
	}
	who, p, ok := strings.Cut(strings.TrimSpace(string(data)), " ")
	if !ok {
		return "", 0
	}
	pid, _ = strconv.Atoi(p)
	return who, pid
}

// CursorHeld reports whether some process holds the watcher's lock now, and
// false for known when that cannot be told without taking the lock: it reads
// the kernel's lock table, /proc/locks, which only Linux has.
func (s *Store) CursorHeld(name string) (held, known bool) {
	info, err := os.Stat(s.cursorPath(name) + ".lock")
	if errors.Is(err, fs.ErrNotExist) {
		return false, true
	}
	if err != nil {
		return false, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, false
	}
	data, err := os.ReadFile("/proc/locks")
	if err != nil {
		return false, false
	}
	// A line is "1: FLOCK  ADVISORY  WRITE <pid> <major>:<minor>:<inode> 0 EOF";
	// a waiter's line has "->" after the number.
	suffix := ":" + strconv.FormatUint(st.Ino, 10)
	for line := range strings.SplitSeq(string(data), "\n") {
		if f := strings.Fields(line); len(f) >= 6 && f[1] == "FLOCK" && strings.HasSuffix(f[5], suffix) {
			return true, true
		}
	}
	return false, true
}

// Retention of RecordMainTranscript. Main sessions are grouped by the Claude
// project folder of their transcript and by their owner, so a folder's newest
// main session is never pushed out by main sessions of other folders, nor by
// the labelled mains (hrk main --name) of its own: each group keeps its
// newest few, sessions without a transcript share one group per owner, and
// mainSessionsMax only bounds the whole file. The auto re-arm hook moves
// a main session's id to the end on every turn, so only a main session idle
// while others of its own folder start falls out.
const (
	mainSessionsKept      = 8  // sessions without a transcript
	mainSessionsPerFolder = 4  // the newest of a folder plus three older ones
	mainSessionsMax       = 64 // safety bound over all folders
)

func (s *Store) mainSessionsPath() string { return filepath.Join(s.dir, mainSessionsFile) }

const mainSessionsFile = "main-sessions"

// MainSession identifies a main session. An empty Harness marks a legacy
// Claude record; typed identities are scoped by Harness and ID.
type MainSession struct {
	ID         string       `json:"sessionId"`
	Transcript string       `json:"sessionFile"`
	Owner      string       `json:"owner"`
	Harness    task.Harness `json:"harness"`
	Cwd        string       `json:"cwd"`
	UpdatedAt  time.Time    `json:"updatedAt"`
	PaneID     string       `json:"paneId,omitempty"`
}

// MainSessions projects legacy records followed by typed records, each oldest
// first. Typed metadata errors are ignored for legacy callers; resume and bridge
// callers must use TypedMainSessions to distinguish corrupt state from absence.
func (s *Store) MainSessions() []MainSession {
	sessions, _ := s.ReadMainSessions()
	return sessions
}

func readMainSessions(path string) []MainSession {
	out, _ := readMainSessionsFile(path)
	return out
}

// readMainSessionsFile reads the legacy Claude registry; a missing one is
// empty, one that cannot be read is an error.
func readMainSessionsFile(path string) ([]MainSession, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the registered main sessions: %w", err)
	}
	var out []MainSession
	for line := range strings.SplitSeq(string(data), "\n") {
		id, rest, _ := strings.Cut(line, "\t")
		transcript, owner, _ := strings.Cut(rest, "\t")
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, MainSession{ID: id, Transcript: strings.TrimSpace(transcript), Owner: strings.TrimSpace(owner)})
		}
	}
	return out, nil
}

// RecordMainSession remembers the Claude session id of a main session,
// newest last, so the auto re-arm hook still knows that session after a
// resume that lost its environment. Empty ids are ignored.
func (s *Store) RecordMainSession(id string) error { return s.RecordMainTranscript(id, "", "") }

// RecordMainTranscript records a main session as RecordMainSession does,
// with its transcript, so usage can read it, and the owner its hook
// watches, so spawn can report to it from any folder. An empty transcript or
// owner keeps the one recorded before.
func (s *Store) RecordMainTranscript(id, transcript, owner string) error {
	if id == "" {
		return nil
	}
	unlock, err := s.Lock("main-sessions")
	if err != nil {
		return err
	}
	defer unlock()
	// A registry that cannot be read is never replaced by one without its rows.
	sessions, err := readMainSessionsFile(s.mainSessionsPath())
	if err != nil {
		return err
	}
	if n := len(sessions); n > 0 && sessions[n-1].ID == id && (transcript == "" || sessions[n-1].Transcript == transcript) &&
		(owner == "" || sessions[n-1].Owner == owner) {
		return nil
	}
	sessions = slices.DeleteFunc(sessions, func(m MainSession) bool {
		if m.ID == id {
			transcript, owner = cmp.Or(transcript, m.Transcript), cmp.Or(owner, m.Owner)
		}
		return m.ID == id
	})
	sessions = pruneMainSessions(append(sessions, MainSession{ID: id, Transcript: transcript, Owner: owner}), s.linkedMainSessions())
	var b strings.Builder
	for _, m := range sessions {
		b.WriteString(m.ID)
		if m.Transcript != "" || m.Owner != "" {
			b.WriteString("\t" + m.Transcript)
		}
		if m.Owner != "" {
			b.WriteString("\t" + m.Owner)
		}
		b.WriteString("\n")
	}
	return writeFileAtomic(s.mainSessionsPath(), []byte(b.String()))
}

// pruneMainSessions drops, from sessions (oldest first), what the retention
// constants leave out, newest first, and keeps the order. The ids in pinned
// are always kept and count toward no limit: a main's newest parked or
// cleared session must stay listed for its link to count, however many
// sessions of its folder started since.
func pruneMainSessions(sessions []MainSession, pinned map[string]bool) []MainSession {
	perGroup := map[string]int{}
	keep := make([]bool, len(sessions))
	total := 0
	for i := len(sessions) - 1; i >= 0; i-- {
		if pinned[sessions[i].ID] {
			keep[i] = true
			continue
		}
		if total >= mainSessionsMax {
			continue
		}
		group, limit := "", mainSessionsKept
		if t := sessions[i].Transcript; t != "" {
			group, limit = filepath.Dir(t), mainSessionsPerFolder
		}
		group += "\x00" + sessions[i].Owner
		if perGroup[group]++; perGroup[group] <= limit {
			keep[i] = true
			total++
		}
	}
	var out []MainSession
	for i, m := range sessions {
		if keep[i] {
			out = append(out, m)
		}
	}
	return out
}

// ClaudeMainSessions reads Claude's registry alone, oldest first; an error
// means it exists but cannot be read.
func (s *Store) ClaudeMainSessions() ([]MainSession, error) {
	return readMainSessionsFile(s.mainSessionsPath())
}

// LookupMainSessionOwner is MainSessionOwner for a caller that must not
// mistake a registry it cannot read for one without id.
func (s *Store) LookupMainSessionOwner(id string) (string, error) {
	sessions, err := readMainSessionsFile(s.mainSessionsPath())
	for _, m := range sessions {
		if id != "" && m.ID == id {
			return m.Owner, nil
		}
	}
	return "", err
}

// MainSessionOwner returns the owner recorded for main session id, or "".
func (s *Store) MainSessionOwner(id string) string {
	for _, m := range readMainSessions(s.mainSessionsPath()) {
		if id != "" && m.ID == id {
			return m.Owner
		}
	}
	return ""
}

// IsMainSession reports whether RecordMainSession recorded id.
func (s *Store) IsMainSession(id string) bool {
	return MainSessionListed(s.dir, id)
}

// MainSessionListed reports whether RecordMainSession recorded id in the
// state folder dir. It only reads, so a hook can ask before it opens the
// state.
func MainSessionListed(dir, id string) bool {
	return id != "" && slices.ContainsFunc(readMainSessions(filepath.Join(dir, mainSessionsFile)), func(m MainSession) bool { return m.ID == id })
}

func (s *Store) mainProjectsPath(owner string) string {
	return filepath.Join(s.dir, "main-projects-"+CursorName(owner))
}

// MainProject is a project attached to a main session, and when.
type MainProject struct {
	Name  string
	Since time.Time
}

// MainProjects returns the names of the projects hrk main --project attached
// to the main session of owner, in the order given.
func (s *Store) MainProjects(owner string) []string {
	var names []string
	for _, p := range s.MainProjectsSince(owner) {
		names = append(names, p.Name)
	}
	return names
}

// MainProjectsSince returns the projects attached to the main session of
// owner with when each was attached. The file holds one per line, the name
// and then the time after a tab; a line without a time reads as attached
// from the start.
func (s *Store) MainProjectsSince(owner string) []MainProject {
	data, _ := os.ReadFile(s.mainProjectsPath(owner))
	var out []MainProject
	for line := range strings.SplitSeq(string(data), "\n") {
		name, at, _ := strings.Cut(line, "\t")
		if name = strings.TrimSpace(name); name != "" {
			p := MainProject{Name: name}
			p.Since, _ = time.Parse(time.RFC3339Nano, strings.TrimSpace(at))
			out = append(out, p)
		}
	}
	return out
}

// SetMainProjects replaces the projects attached to the main session of
// owner. A project already attached keeps its time; the others are
// attached now.
func (s *Store) SetMainProjects(owner string, names []string) error {
	unlock, err := s.Lock("main-projects-" + CursorName(owner))
	if err != nil {
		return err
	}
	defer unlock()
	old := s.MainProjectsSince(owner)
	var b strings.Builder
	for _, name := range names {
		at := s.now().UTC()
		if i := slices.IndexFunc(old, func(p MainProject) bool { return p.Name == name }); i >= 0 {
			at = old[i].Since
		}
		b.WriteString(name + "\t" + at.Format(time.RFC3339Nano) + "\n")
	}
	return writeFileAtomic(s.mainProjectsPath(owner), []byte(b.String()))
}
