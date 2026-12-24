package agentchat

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// Usage is what an agent says of its context window and of its account's
// limits. A part it did not tell is left out.
type Usage struct {
	// ContextLeft is the part of the context window still free, in percent.
	ContextLeft *float64 `json:"context_left,omitempty"`
	ContextSize int64    `json:"context_size,omitempty"` // in tokens
	// Windows are the account's limits, the shortest first.
	Windows []UsageWindow `json:"windows,omitempty"`
	// At is when the limits were told, in Unix seconds, 0 without limits.
	At int64 `json:"at,omitempty"`
}

// UsageWindow is one limit: Used percent of what Minutes allow.
type UsageWindow struct {
	Minutes  int64   `json:"minutes"`
	Used     float64 `json:"used"`
	ResetsAt int64   `json:"resets_at,omitempty"` // Unix seconds, 0 once past
}

const (
	fiveHours = 5 * 60
	oneWeek   = 7 * 24 * 60
)

// UsageOf returns the usage of the agent s follows, as last read by Entries,
// nil when it told nothing. A limit whose reset went by since is at 0.
func UsageOf(s Source, now time.Time) *Usage {
	var u Usage
	switch c := s.(type) {
	case *claudeChat:
		u = readClaudeUsage(c.home, c.sessionID)
	case *codexChat:
		u = c.usage
	}
	if u.ContextLeft == nil && len(u.Windows) == 0 {
		return nil
	}
	u.Windows = slices.Clone(u.Windows)
	for i := range u.Windows {
		if w := &u.Windows[i]; w.ResetsAt != 0 && w.ResetsAt <= now.Unix() {
			w.Used, w.ResetsAt = 0, 0
		}
	}
	return &u
}

// ---- Claude Code gives its usage to its status line only, as JSON on the
// standard input. `neonmux status-line` stands there and keeps it in the
// config directory: one file per session, and one for the account's limits,
// which any session can tell.

const claudeLimits = "limits"

var claudeUsageName = regexp.MustCompile(`^[0-9A-Za-z-]+$`)

// usageKept is how long the usage of a session no longer running is kept.
const usageKept = 7 * 24 * time.Hour

func claudeUsageDir(home string) string { return filepath.Join(home, "neonmux-usage") }

func readUsageFile(home, name string) (u Usage, ok bool) {
	if home == "" || !claudeUsageName.MatchString(name) {
		return u, false
	}
	data, err := os.ReadFile(filepath.Join(claudeUsageDir(home), name+".json"))
	if err != nil || json.Unmarshal(data, &u) != nil {
		return Usage{}, false
	}
	return u, true
}

func readClaudeUsage(home, session string) Usage {
	u, _ := readUsageFile(home, session)
	if l, ok := readUsageFile(home, claudeLimits); ok {
		u.Windows, u.At = l.Windows, l.At
	}
	return u
}

// SaveClaudeUsage keeps what Claude Code gave its status line (data) in its
// config directory home.
func SaveClaudeUsage(home string, data []byte, now time.Time) error {
	type limit struct {
		Used     *float64 `json:"used_percentage"`
		ResetsAt float64  `json:"resets_at"`
	}
	var in struct {
		SessionID string `json:"session_id"`
		Context   struct {
			Size int64    `json:"context_window_size"`
			Used *float64 `json:"used_percentage"`
		} `json:"context_window"`
		Limits struct {
			FiveHour limit `json:"five_hour"`
			SevenDay limit `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	if home == "" || in.SessionID == claudeLimits || !claudeUsageName.MatchString(in.SessionID) {
		return errors.New("status line: no session")
	}
	u := Usage{ContextSize: in.Context.Size}
	if in.Context.Used != nil {
		left := max(0, 100-*in.Context.Used)
		u.ContextLeft = &left
	}
	for _, l := range []struct {
		minutes int64
		limit
	}{{fiveHours, in.Limits.FiveHour}, {oneWeek, in.Limits.SevenDay}} {
		if l.Used != nil {
			u.Windows = append(u.Windows, UsageWindow{Minutes: l.minutes, Used: *l.Used, ResetsAt: int64(l.ResetsAt)})
		}
	}
	prev, seen := readUsageFile(home, in.SessionID)
	if len(u.Windows) > 0 {
		u.At = now.Unix()
	}
	// A session left alone draws its status line again with the limits of
	// its last answer: only limits that moved say something of the account.
	moved := len(u.Windows) > 0 && !slices.Equal(prev.Windows, u.Windows)
	if !seen {
		if err := os.MkdirAll(claudeUsageDir(home), 0o700); err != nil {
			return err
		}
		pruneUsage(home, now)
	}
	if err := writeUsageFile(home, in.SessionID, u); err != nil {
		return err
	}
	if !moved {
		return nil
	}
	return writeUsageFile(home, claudeLimits, Usage{Windows: u.Windows, At: u.At})
}

func writeUsageFile(home, name string, u Usage) error {
	data, err := json.Marshal(u)
	if err != nil {
		return err
	}
	dir := claudeUsageDir(home)
	tmp, err := os.CreateTemp(dir, "*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, name+".json"))
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

func pruneUsage(home string, now time.Time) {
	dir := claudeUsageDir(home)
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if st, err := f.Info(); err == nil && now.Sub(st.ModTime()) > usageKept {
			os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}

// ---- Codex writes its usage in the transcript, after each answer.

// codexBaseline is what Codex takes off the window before it counts the
// part left: its prompt and tools, always there. Same count here, to show
// the same number.
const codexBaseline = 12000

type codexLimit struct {
	Used     float64 `json:"used_percent"`
	Minutes  int64   `json:"window_minutes"`
	ResetsAt int64   `json:"resets_at"`
}

// codexTokens is the payload of a token_count event; either part can be null.
type codexTokens struct {
	Info *struct {
		Last struct {
			Total int64 `json:"total_tokens"`
		} `json:"last_token_usage"`
		Window int64 `json:"model_context_window"`
	} `json:"info"`
	Limits *struct {
		ID        string      `json:"limit_id"`
		Primary   *codexLimit `json:"primary"`
		Secondary *codexLimit `json:"secondary"`
	} `json:"rate_limits"`
}

func (u *Usage) addCodex(line []byte) {
	var event struct {
		Timestamp time.Time   `json:"timestamp"`
		Payload   codexTokens `json:"payload"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	if i := event.Payload.Info; i != nil && i.Window > codexBaseline {
		room := float64(i.Window - codexBaseline)
		used := float64(max(0, i.Last.Total-codexBaseline))
		left := max(0, 100*(room-used)/room)
		u.ContextLeft, u.ContextSize = &left, i.Window
	}
	// Another limit_id is the limit of one model apart, not the account's.
	l := event.Payload.Limits
	if l == nil || (l.ID != "" && l.ID != "codex") {
		return
	}
	var windows []UsageWindow
	for _, w := range []*codexLimit{l.Primary, l.Secondary} {
		if w != nil && w.Minutes > 0 {
			windows = append(windows, UsageWindow{Minutes: w.Minutes, Used: w.Used, ResetsAt: w.ResetsAt})
		}
	}
	if len(windows) == 0 {
		return
	}
	slices.SortFunc(windows, func(a, b UsageWindow) int { return int(a.Minutes - b.Minutes) })
	u.Windows, u.At = windows, event.Timestamp.Unix()
}
