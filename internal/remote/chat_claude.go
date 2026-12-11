package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Claude Code keeps one small JSON file per running process in <home>/sessions
// and appends its conversation to a transcript under <home>/projects. The
// reader tails that transcript: the phone gets the last messages while the
// agent works, without the agent being asked anything.

// claudeSession is what sessions/<pid>.json holds of a running process. Only
// sessionId matters here, the other fields are Claude's own.
type claudeSession struct {
	SessionID string `json:"sessionId"`
}

// claudeLine is one line of a transcript, trimmed to what the phone shows.
type claudeLine struct {
	Type        string `json:"type"`
	UUID        string `json:"uuid"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"`
	Origin      struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message struct {
		// Content is a string (a user message) or an array of blocks.
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment struct {
		Type   string `json:"type"`
		Prompt string `json:"prompt"`
		Origin struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	} `json:"attachment"`
	Operation string          `json:"operation"` // a queue-operation line
	Timestamp string          `json:"timestamp"`
	Content   json.RawMessage `json:"content"` // top-level, of a queue-operation line
}

// claudeBlock is one block of a message's content: the text shown, or the
// name of the tool the agent called.
type claudeBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
}

// claudeChat tails the transcript of one Claude Code process. One reader per
// process, used by the connection's loop only: no lock.
type claudeChat struct {
	home      string
	pid       int
	sessionID string // the session being followed, "" before the first read
	path      string // its transcript, "" until it is found
	offset    int64  // byte offset of the end of the last complete line parsed
	bytesRead int64  // bytes read from that transcript so far

	list []ChatEntry // the last chatMax entries, oldest first

	// pending holds the texts shown from an enqueue and not delivered yet.
	pending map[string]bool
}

// newClaudeChat returns the reader of the Claude Code process pid, whose
// config directory is home (~/.claude in production). It reads nothing yet:
// the files may not be there when the process starts.
func newClaudeChat(home string, pid int) ChatSource {
	return &claudeChat{home: home, pid: pid}
}

// Entries returns the last entries of the session the process runs now. The
// session file is read again every call: Claude Code writes a new one when
// the conversation is cleared or resumed, and then the transcript changes.
func (c *claudeChat) Entries() ([]ChatEntry, bool, error) {
	id, err := c.currentSession()
	if err != nil {
		return nil, false, err
	}
	// A new session changes the list even before its transcript says
	// anything: the phone must drop the previous conversation.
	switched := id != c.sessionID
	if switched {
		c.start(id)
	}
	added, err := c.readNew()
	if err != nil {
		return nil, false, err
	}
	return c.list, added || switched, nil
}

// currentSession returns the session id of the process. A missing or broken
// file is an error, not an empty list: a later call may succeed, Claude Code
// writes it a moment after the process starts.
func (c *claudeChat) currentSession() (string, error) {
	data, err := os.ReadFile(filepath.Join(c.home, "sessions", fmt.Sprintf("%d.json", c.pid)))
	if err != nil {
		return "", fmt.Errorf("claude session %d: %w", c.pid, err)
	}
	var s claudeSession
	if err := json.Unmarshal(data, &s); err != nil {
		return "", fmt.Errorf("claude session %d: %w", c.pid, err)
	}
	if s.SessionID == "" {
		return "", errors.New("claude session: no sessionId")
	}
	return s.SessionID, nil
}

// start follows the transcript of session id from its beginning, dropping
// what was read of the previous one. A transcript not found yet is not an
// error here: Entries reports it once it knows there should be one.
func (c *claudeChat) start(id string) {
	c.sessionID = id
	c.list = nil
	c.pending = nil
	c.offset = 0
	c.bytesRead = 0
	c.path = ""

	// The directory name is Claude's own (the working directory with its
	// separators turned into dashes), so it is looked up, not computed.
	matches, _ := filepath.Glob(filepath.Join(c.home, "projects", "*", id+".jsonl"))
	if len(matches) > 0 {
		c.path = matches[0]
	}
}

// readNew parses the lines appended since the last complete line and says
// whether the entry list changed. A transcript grows to megabytes while only
// its end is shown, so the first read starts at most chatTailMax bytes before
// the end; a partial line there is dropped up to its newline.
func (c *claudeChat) readNew() (bool, error) {
	if c.path == "" {
		return false, fmt.Errorf("claude session %s: no transcript", c.sessionID)
	}
	st, err := os.Stat(c.path)
	if err != nil {
		return false, fmt.Errorf("claude transcript: %w", err)
	}
	size := st.Size()

	start := c.offset
	tailSkip := false
	switch {
	case c.offset == 0 && size > chatTailMax:
		start = size - chatTailMax
		tailSkip = true
	case c.offset > size:
		// Truncated or rewritten from scratch: read it all again.
		c.offset, c.list = 0, nil
		start = 0
	}

	data, err := readAt(c.path, start, size-start)
	if err != nil {
		return false, err
	}
	c.bytesRead += int64(len(data))

	pos := start // absolute position in the file of data[0]

	if tailSkip {
		// The tail cut the first line in two: it is not a line.
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return false, nil // nothing complete in the whole tail
		}
		data = data[i+1:]
		pos += int64(i + 1)
	}

	// The last line may be half written: it is read again once complete.
	i := bytes.LastIndexByte(data, '\n')
	if i < 0 {
		return false, nil
	}
	data = data[:i+1]
	c.offset = pos + int64(i+1)

	var added bool
	for len(data) > 0 {
		line := data
		if j := bytes.IndexByte(line, '\n'); j >= 0 {
			line, data = line[:j], line[j+1:]
		} else {
			data = nil
		}
		added = c.parseLine(line) || added
	}
	return added, nil
}

// readAt returns the bytes of path from off up to n. A short read is not an
// error: the file may be appended to while it is read.
func readAt(path string, off, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("claude transcript: %w", err)
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, fmt.Errorf("claude transcript: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, n))
	if err != nil {
		return nil, fmt.Errorf("claude transcript: %w", err)
	}
	return data, nil
}

// parseLine adds what one transcript line shows to the entries and says
// whether it did. A line that is not JSON, or of a type the phone does not
// show, gives nothing: it is skipped, not an error. Claude Code writes
// whatever it likes in there while it works.
func (c *claudeChat) parseLine(line []byte) bool {
	var l claudeLine
	if err := json.Unmarshal(line, &l); err != nil {
		return false
	}
	if l.IsSidechain || l.IsMeta {
		return false // a subagent's turn, or Claude's own note
	}
	if l.Type == "user" && l.Origin.Kind != "" && l.Origin.Kind != "human" {
		return false // a task notification delivered between two turns
	}
	if l.Type == "queue-operation" {
		// A message queued while Claude works is recorded as an enqueue of
		// its text: it shows at once, and the delivery (a queued_command
		// attachment) does not show it again.
		if l.Operation != "enqueue" {
			return false
		}
		var text string
		if err := json.Unmarshal(l.Content, &text); err != nil {
			return false
		}
		if strings.HasPrefix(text, "<task-notification") {
			return false
		}
		c.add(ChatEntry{ID: "queued-" + l.Timestamp, Role: "user", Text: clipChatText(text)})
		if c.pending == nil {
			c.pending = make(map[string]bool)
		}
		c.pending[text] = true
		return true
	}
	if l.Type == "attachment" {
		// A message typed while Claude works is queued and recorded as an
		// attachment of type queued_command, origin human. It shows as the
		// user's; anything else queued the same way (a task notification)
		// does not.
		if l.Attachment.Type == "queued_command" && l.Attachment.Origin.Kind == "human" {
			if l.Attachment.Prompt == "" {
				return false
			}
			if c.pending[l.Attachment.Prompt] {
				delete(c.pending, l.Attachment.Prompt)
				return false // already shown by the enqueue
			}
			c.add(ChatEntry{ID: l.UUID, Role: "user", Text: clipChatText(l.Attachment.Prompt)})
			return true
		}
		return false
	}
	if l.Type != "user" && l.Type != "assistant" {
		return false
	}

	var content []claudeBlock
	if len(l.Message.Content) > 0 && l.Message.Content[0] == '[' {
		if err := json.Unmarshal(l.Message.Content, &content); err != nil {
			return false
		}
	} else {
		// A user message whose content is a plain string.
		var s string
		if err := json.Unmarshal(l.Message.Content, &s); err != nil {
			return false
		}
		content = []claudeBlock{{Type: "text", Text: s}}
	}

	blockIdx := 0
	for _, b := range content {
		switch b.Type {
		case "text":
			if l.Type == "user" && isClaudeCommand(b.Text) {
				continue // a slash command, not something the user typed
			}
			c.add(ChatEntry{ID: blockID(l.UUID, blockIdx), Role: l.Type, Text: clipChatText(b.Text)})
			blockIdx++
		case "tool_use":
			c.add(ChatEntry{ID: blockID(l.UUID, blockIdx), Role: "tool", Text: b.Name})
			blockIdx++
		default:
			// thinking, tool_result and anything else stay out.
		}
	}
	// Not the length: at chatMax, an entry in pushes one out.
	return blockIdx > 0
}

// blockID returns the ID for a kept block of a line: the uuid for the first
// one, uuid+"#1", "#2" ... for subsequent ones.
func blockID(uuid string, idx int) string {
	if idx == 0 {
		return uuid
	}
	return fmt.Sprintf("%s#%d", uuid, idx)
}

// add keeps e as the last entry, at most chatMax of them: the phone shows the
// end of the conversation, and the beginning is long gone from its screen.
func (c *claudeChat) add(e ChatEntry) {
	c.list = append(c.list, e)
	if over := len(c.list) - chatMax; over > 0 {
		c.list = c.list[over:]
	}
}

// isClaudeCommand reports whether s is a command Claude Code wrote in place
// of the user's message (<command-name>, <local-command-...>), which the
// phone has no use for.
func isClaudeCommand(s string) bool {
	return strings.HasPrefix(s, "<command-") || strings.HasPrefix(s, "<local-command")
}

// clipChatText cuts s to at most chatTextMax bytes on a rune boundary: the
// phone shows it as markdown and must not get half a character.
func clipChatText(s string) string {
	if len(s) <= chatTextMax {
		return s
	}
	i := chatTextMax
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}
