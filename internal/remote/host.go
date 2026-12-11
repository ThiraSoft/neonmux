package remote

import (
	"time"

	"github.com/ThiraSoft/neonmux/vt"
)

// Watcher follows one session. Every method may be called under the
// session's read lock and must not block: the watcher only records that
// something happened and builds its frame later, from its own goroutine.
type Watcher interface {
	Changed() // the screen may have changed (output, resize, scroll of the screen)
	Exited()
	Size() (cols, rows int) // the size this watcher wants when it owns the session
	CellPx() (w, h int)
}

type SessionInfo struct {
	Key    string     `json:"key"`
	Name   string     `json:"name"`
	Cwd    string     `json:"cwd"`
	Garage bool       `json:"garage"`
	Agent  *AgentInfo `json:"agent,omitempty"`
	// the foreground program when the phone can read its conversation (HasChat)
	Chat string `json:"chat,omitempty"`
}

type AgentInfo struct {
	State string    `json:"state"`
	Kind  string    `json:"kind"`
	Msg   string    `json:"msg"`
	Since time.Time `json:"since"`
}

// Palette is the window's theme (server.Colors), or the default theme's.
type Palette struct {
	FG, BG, Cursor  [3]uint8
	Accent, Accent2 [3]uint8
	P               [256][3]uint8
}

type Host interface {
	Sessions() []SessionInfo
	Watch(key string, w Watcher) (unwatch func(), ok bool)
	Terminal(key string) *vt.Terminal      // read under its Lock
	Input(key string, w Watcher, b []byte) // w becomes the owner (Task 1 rule)
	Take(key string, w Watcher)            // w becomes the owner, as Input does, without input
	SetSize(key string, w Watcher)         // w.Size() changed; applied if w owns key
	Palette() Palette
	// Foreground names the process in the foreground of key (claude, nvim…),
	// empty if unknown.
	Foreground(key string) string
	// ForegroundPid is the process id of the program in the foreground of
	// key (its process group), 0 if unknown.
	ForegroundPid(key string) int
	// NewTerm opens a terminal of that size, as the window opens its own,
	// and returns its key once Sessions lists it. It may take seconds.
	NewTerm(cols, rows int) (key string, err error)
	// Schedule queues text, typed then entered, on key at atStr.
	Schedule(key, atStr, text string) (ScheduleJob, error)
	// DetectLimit looks for a usage limit on key's screen.
	DetectLimit(key string) (LimitMsg, error)
	// ScheduleList returns every job to come, the next one first.
	ScheduleList() []ScheduleJob
	// ScheduleCancel cancels a job by id.
	ScheduleCancel(id string) bool
}
