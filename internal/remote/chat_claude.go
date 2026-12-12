package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Claude Code keeps one small JSON file per running process in <home>/sessions
// and appends its conversation to a transcript under <home>/projects. The
// reader tails that transcript: the phone gets the last messages while the
// agent works, without the agent being asked anything.

// claudeSession is what sessions/<pid>.json holds of a running process:
// sessionId, and for agentkit the path of its transcript, which may lie
// outside projects (a file given with -session). The other fields are the
// agent's own.
type claudeSession struct {
	SessionID  string `json:"sessionId"`
	Transcript string `json:"transcript"`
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
		// Model is "<synthetic>" for a message Claude Code writes itself.
		Model string `json:"model"`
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

// claudeBlock is one block of a message's content: the text shown, the name
// of the tool the agent called, or the text of a thinking block.
type claudeBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Name     string `json:"name"`
	Thinking string `json:"thinking"`
}

// claudeChat tails the transcript of one Claude Code process. One reader per
// process, used by the connection's loop only: no lock.
type claudeChat struct {
	home       string
	pid        int
	sessionID  string // the session being followed, "" before the first read
	transcript string // the transcript its pid file names (agentkit), "" for Claude's
	path       string // its transcript, "" until it is found
	offset     int64  // byte offset of the end of the last complete line parsed
	bytesRead  int64  // bytes read from that transcript so far

	list []ChatEntry // the last chatMax entries, oldest first

	// queue mirrors Claude's queue of messages, oldest first: a dequeue
	// names nothing and takes the head.
	queue []queuedItem
	// delivered holds the texts that left the queue and whose delivery (an
	// attachment or a user line) is still to come: it was shown already.
	delivered map[string]int
}

// queuedItem is one message in Claude's queue. id is the entry showing it, ""
// for a task notification, which does not show.
type queuedItem struct {
	text string
	id   string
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
	s, err := c.currentSession()
	if err != nil {
		return nil, false, err
	}
	// A new session changes the list even before its transcript says
	// anything: the phone must drop the previous conversation.
	switched := s.SessionID != c.sessionID
	if switched {
		c.start(s)
	}
	added, err := c.readNew()
	if err != nil {
		return nil, false, err
	}
	return c.list, added || switched, nil
}

// currentSession returns the session of the process. A missing or broken
// file is an error, not an empty list: a later call may succeed, Claude Code
// writes it a moment after the process starts.
func (c *claudeChat) currentSession() (claudeSession, error) {
	var s claudeSession
	data, err := os.ReadFile(filepath.Join(c.home, "sessions", fmt.Sprintf("%d.json", c.pid)))
	if err != nil {
		return s, fmt.Errorf("claude session %d: %w", c.pid, err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("claude session %d: %w", c.pid, err)
	}
	if s.SessionID == "" {
		return s, errors.New("claude session: no sessionId")
	}
	return s, nil
}

// start follows the transcript of session s from its beginning, dropping
// what was read of the previous one. The transcript is found by readNew:
// a session only gets one with its first message.
func (c *claudeChat) start(s claudeSession) {
	c.sessionID = s.SessionID
	c.transcript = s.Transcript
	c.list = nil
	c.queue = nil
	c.delivered = nil
	c.offset = 0
	c.bytesRead = 0
	c.path = ""
}

// findTranscript sets the path of the session's transcript once it exists:
// the one agentkit names, else the one Claude Code keeps under projects,
// in a directory named after its own fashion (the working directory with
// its separators turned into dashes), so looked up, not computed.
func (c *claudeChat) findTranscript() {
	if c.transcript != "" {
		if _, err := os.Stat(c.transcript); err == nil {
			c.path = c.transcript
		}
		return
	}
	matches, _ := filepath.Glob(filepath.Join(c.home, "projects", "*", c.sessionID+".jsonl"))
	if len(matches) > 0 {
		c.path = matches[0]
	}
}

// readNew parses the lines appended since the last complete line and says
// whether the entry list changed. A transcript not written yet is an empty
// conversation, not an error: the phone shows nothing rather than a path. A transcript grows to megabytes while only
// its end is shown, so the first read starts at most chatTailMax bytes before
// the end; a partial line there is dropped up to its newline.
func (c *claudeChat) readNew() (bool, error) {
	if c.path == "" {
		c.findTranscript()
		if c.path == "" {
			return false, nil // nothing said yet: an empty conversation
		}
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
		return c.queueOp(l)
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
			if shown, changed := c.takeDelivery(l.Attachment.Prompt); shown {
				return changed // already shown by the enqueue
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
		if l.Type == "user" {
			// A queued message taken at the end of a turn comes back as a
			// plain user line: the enqueue showed it already.
			if shown, changed := c.takeDelivery(s); shown {
				return changed
			}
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
			if l.Message.Model == "<synthetic>" && strings.TrimSpace(b.Text) == "No response requested." {
				continue // written by Claude Code on taking up a cut turn
			}
			c.add(ChatEntry{ID: blockID(l.UUID, blockIdx), Role: l.Type, Text: clipChatText(b.Text)})
			blockIdx++
		case "thinking":
			// Claude Code writes the thinking it did empty, its signature
			// only. A thinking with text is a reply written in place of a
			// text block (the terminal shows it as one): it shows, and the
			// car mode reads it, as the assistant's.
			t := strings.TrimSpace(b.Thinking)
			if l.Type != "assistant" || t == "" {
				continue
			}
			c.add(ChatEntry{ID: blockID(l.UUID, blockIdx), Role: "assistant", Text: clipChatText(t)})
			blockIdx++
		case "tool_use":
			c.add(ChatEntry{ID: blockID(l.UUID, blockIdx), Role: "tool", Text: b.Name})
			blockIdx++
		default:
			// tool_result and anything else stay out.
		}
	}
	// Not the length: at chatMax, an entry in pushes one out.
	return blockIdx > 0
}

// queueOp follows Claude's queue: an enqueue shows the message at once, as
// queued; a dequeue (the head) or a remove (by its text) takes it out, and
// the entry no longer shows as queued. A task notification is in the queue
// too, so that a dequeue takes the right one, but it never shows.
func (c *claudeChat) queueOp(l claudeLine) bool {
	switch l.Operation {
	case "enqueue":
		var text string
		if err := json.Unmarshal(l.Content, &text); err != nil {
			return false
		}
		if strings.HasPrefix(text, "<task-notification") {
			c.queue = append(c.queue, queuedItem{text: text})
			return false
		}
		id := "queued-" + l.Timestamp
		c.queue = append(c.queue, queuedItem{text: text, id: id})
		c.add(ChatEntry{ID: id, Role: "user", Text: clipChatText(text), Queued: true})
		return true
	case "dequeue":
		if len(c.queue) == 0 {
			return false
		}
		it := c.queue[0]
		c.queue = c.queue[1:]
		return c.leave(it)
	case "remove":
		var text string
		if err := json.Unmarshal(l.Content, &text); err != nil {
			return false
		}
		for i, it := range c.queue {
			if it.text == text {
				c.queue = slices.Delete(c.queue, i, i+1)
				return c.leave(it)
			}
		}
	}
	return false
}

// leave records that it left the queue: its delivery is still to come, and
// its entry is no longer queued. It says whether the entry list changed.
func (c *claudeChat) leave(it queuedItem) bool {
	if it.id == "" {
		return false
	}
	if c.delivered == nil {
		c.delivered = make(map[string]int)
	}
	c.delivered[it.text]++
	for i := range c.list {
		if c.list[i].ID == it.id {
			c.list[i].Queued = false
			return true
		}
	}
	return false
}

// takeDelivery says whether the delivery of text is that of a message the
// enqueue showed already, and whether the entry list changed. A delivery
// can come with no dequeue or remove seen before it: the message leaves the
// queue then.
func (c *claudeChat) takeDelivery(text string) (shown, changed bool) {
	if n := c.delivered[text]; n > 0 {
		if n == 1 {
			delete(c.delivered, text)
		} else {
			c.delivered[text] = n - 1
		}
		return true, false
	}
	for i, it := range c.queue {
		if it.id != "" && it.text == text {
			c.queue = slices.Delete(c.queue, i, i+1)
			changed = c.leave(it)
			c.takeDelivery(text)
			return true, changed
		}
	}
	return false, false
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
