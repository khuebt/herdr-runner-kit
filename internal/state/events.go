package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// EventVersion is the version of one event line, written as "v".
const EventVersion = 1

// Event is one line of events.jsonl. Owner is copied from the task so that a
// main session's wait can filter the log without reading every task file.
type Event struct {
	V         int         `json:"v"`
	TS        time.Time   `json:"ts"`
	Task      string      `json:"task,omitempty"`
	Owner     string      `json:"owner,omitempty"`
	Type      string      `json:"type"`
	SessionID string      `json:"sessionId,omitempty"`
	Status    task.Status `json:"status,omitempty"`
	Summary   string      `json:"summary,omitempty"`
	Outputs   []string    `json:"outputs,omitempty"`
	Question  string      `json:"question,omitempty"`
	// Decisions are the open questions a done runner settled itself.
	Decisions []string `json:"decisions,omitempty"`
	// Git describes the task's checkout when its runner reported, so a
	// line shows the state of that report, not a later one.
	Git string `json:"git,omitempty"`
	// Attempt is the task's agent session when it is past the first, so
	// news and replies name the session they belong to.
	Attempt int `json:"attempt,omitempty"`
	// NotifyAttempts counts Telegram HTTP requests, including retries across chats.
	NotifyAttempts int `json:"notifyAttempts,omitempty"`
	// Quiet marks news the main session need not wake for: it comes with
	// the next wake instead. It is decided when the event is written,
	// because a later look would see a chain's next task already running.
	Quiet bool `json:"quiet,omitempty"`
}

// EventsPath returns the path of the global event log.
func (s *Store) EventsPath() string { return filepath.Join(s.dir, "events.jsonl") }

var syncEventFile = (*os.File).Sync

// Append writes one event as a single line. The write happens under an flock
// on the log itself with O_APPEND, so concurrent writers never interleave.
func (s *Store) Append(ev Event) error {
	ev.V = EventVersion
	if ev.TS.IsZero() {
		ev.TS = s.now().UTC()
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	line = append(line, '\n')

	f, err := os.OpenFile(s.EventsPath(), os.O_CREATE|os.O_RDWR|os.O_APPEND, filePerm)
	if err != nil {
		return fmt.Errorf("open event log: %w", err)
	}
	defer func() { _ = f.Close() }()
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("lock event log: %w", err)
	}
	// A killed writer can leave a partial line. Separate it before appending so
	// that the next accepted event cannot disappear into malformed JSON.
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat event log: %w", err)
	}
	if info.Size() > 0 {
		var tail [1]byte
		if _, err := f.ReadAt(tail[:], info.Size()-1); err != nil {
			return fmt.Errorf("read event tail: %w", err)
		}
		if tail[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if n, err := f.Write(line); err != nil || n != len(line) {
		if err == nil {
			err = io.ErrShortWrite
		}
		return fmt.Errorf("append event: %w", err)
	}
	if err := syncEventFile(f); err != nil {
		return fmt.Errorf("sync event log: %w", err)
	}
	return fsutil.SyncDir(s.dir)
}

// ReadEventsSince returns the complete events written at or after byte offset
// and the offset just past the last complete line. A trailing partial line is
// left for the next call. A line that does not parse is skipped, so one bad
// line can never wedge every reader.
func (s *Store) ReadEventsSince(offset int64) ([]Event, int64, error) {
	events, _, next, err := s.ReadEventsEnds(offset)
	return events, next, err
}

// ReadEventsEnds is ReadEventsSince that also returns, for each event, the
// offset just past its line, so one read can be split at any offset.
func (s *Store) ReadEventsEnds(offset int64) (events []Event, ends []int64, next int64, err error) {
	f, err := os.Open(s.EventsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, offset, nil
	}
	if err != nil {
		return nil, nil, offset, fmt.Errorf("open event log: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, nil, offset, fmt.Errorf("seek event log: %w", err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, offset, fmt.Errorf("read event log: %w", err)
	}
	end := bytes.LastIndexByte(data, '\n')
	if end < 0 {
		return nil, nil, offset, nil
	}
	pos := offset
	for line := range bytes.SplitSeq(data[:end], []byte{'\n'}) {
		pos += int64(len(line)) + 1
		var ev Event
		if len(line) == 0 || json.Unmarshal(line, &ev) != nil {
			continue
		}
		events = append(events, ev)
		ends = append(ends, pos)
	}
	return events, ends, offset + int64(end) + 1, nil
}
