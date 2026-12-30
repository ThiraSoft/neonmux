package agentchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// geminiChat follows Gemini's Antigravity CLI (agy). While it runs, the
// process keeps <home>/presence/<conversation>.lock open: that ties it to its
// conversation, whose transcript is under <home>/brain/<conversation>.
type geminiChat struct {
	chatTail
	home    string
	pid     int
	conv    string
	looked  time.Time // last look at the open files
	openLog func(pid int) []string
}

func newGeminiChat(home string, pid int) Source {
	return &geminiChat{home: home, pid: pid, openLog: openFiles}
}

var geminiLock = regexp.MustCompile(`/presence/([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\.lock$`)

// openFiles lists the files process pid holds open: /proc on Linux, lsof
// elsewhere.
func openFiles(pid int) []string {
	var out []string
	if runtime.GOOS == "linux" {
		dir := fmt.Sprintf("/proc/%d/fd", pid)
		fds, _ := os.ReadDir(dir)
		for _, fd := range fds {
			if p, err := os.Readlink(filepath.Join(dir, fd.Name())); err == nil {
				out = append(out, p)
			}
		}
		return out
	}
	b, _ := exec.Command("lsof", "-nP", "-w", "-Fn", "-p", fmt.Sprint(pid)).Output()
	for line := range strings.SplitSeq(string(b), "\n") {
		if p, ok := strings.CutPrefix(line, "n"); ok {
			out = append(out, p)
		}
	}
	return out
}

// geminiLookEvery spaces the looks at the open files once the conversation
// is known: another one can be resumed in the same process.
const geminiLookEvery = 3 * time.Second

// resolve finds the conversation the process is in. Of several locks, the
// last one taken is it.
func (c *geminiChat) resolve() string {
	if c.conv != "" && time.Since(c.looked) < geminiLookEvery {
		return c.conv
	}
	c.looked = time.Now()
	var id string
	var last time.Time
	for _, p := range c.openLog(c.pid) {
		m := geminiLock.FindStringSubmatch(p)
		if m == nil {
			continue
		}
		var at time.Time
		if st, err := os.Stat(p); err == nil {
			at = st.ModTime()
		}
		if id == "" || at.After(last) {
			id, last = m[1], at
		}
	}
	return id
}

func (c *geminiChat) Entries() ([]Entry, bool, error) {
	if c.home == "" {
		return nil, false, errors.New("no Gemini directory")
	}
	id := c.resolve()
	if id == "" {
		return nil, false, errors.New("waiting for the Gemini conversation")
	}
	switched := id != c.conv
	if switched {
		c.chatTail = chatTail{}
		c.conv = id
	}
	if c.path == "" {
		// Written with the first message. transcript.jsonl beside it cuts
		// each message at 4000 characters.
		p := filepath.Join(c.home, "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
		if _, err := os.Stat(p); err == nil {
			c.path = p
		}
	}
	changed, err := c.readNew(func(line []byte, _ int64) bool { return c.parseLine(line) })
	if err != nil {
		return nil, false, err
	}
	return c.list, changed || switched, nil
}

// geminiMedia is a file a step gave the model: a copy agy made.
type geminiMedia struct {
	Mime string `json:"mime_type"`
	URI  string `json:"uri"`
}

func (c *geminiChat) parseLine(line []byte) bool {
	var l struct {
		Step    int           `json:"step_index"`
		Source  string        `json:"source"`
		Type    string        `json:"type"`
		Content string        `json:"content"`
		Media   []geminiMedia `json:"media"`
		Tools   []struct {
			Name string `json:"name"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(line, &l) != nil {
		return false
	}
	id := fmt.Sprintf("%s:%d", c.conv, l.Step)
	switch {
	case l.Type == "USER_INPUT" && l.Source == "USER_EXPLICIT":
		text := geminiRequest(l.Content)
		if text == "" {
			return false
		}
		c.add(Entry{ID: id, Role: "user", Text: Clip(text)})
		return true
	case l.Type == "PLANNER_RESPONSE":
		n := 0
		if strings.TrimSpace(l.Content) != "" {
			c.add(Entry{ID: id, Role: "assistant", Text: Clip(l.Content)})
			n++
		}
		for _, t := range l.Tools {
			if t.Name != "" {
				c.add(Entry{ID: blockID(id, n), Role: "tool", Text: Clip(t.Name)})
				n++
			}
		}
		return n > 0
	case l.Source == "MODEL":
		if m := seenFiles(l.Media); m != nil {
			c.add(Entry{ID: id, Role: "seen", Media: m})
			return true
		}
	}
	return false
}

// geminiRequest is what the user typed, out of the tags agy wraps it in with
// notes of its own.
func geminiRequest(s string) string {
	if _, rest, ok := strings.Cut(s, "<USER_REQUEST>"); ok {
		s = rest
		if i := strings.LastIndex(s, "</USER_REQUEST>"); i >= 0 {
			s = s[:i]
		}
	}
	return strings.TrimSpace(s)
}
