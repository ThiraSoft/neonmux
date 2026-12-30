package agentchat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
	// A conversation sent to the background goes on in another process: the
	// pane's names the job in ParkedJobID, the job's own file in JobID.
	JobID       string `json:"jobId"`
	ParkedJobID string `json:"parkedJobId"`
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
		Type string `json:"type"`
		// Prompt is a string, or blocks when it was sent from the Claude app.
		Prompt json.RawMessage `json:"prompt"`
		Origin struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	} `json:"attachment"`
	Operation string `json:"operation"` // a queue-operation line
	Timestamp string `json:"timestamp"`
	// ToolUseResult is the outcome of a tool in the tool's own shape.
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Content       json.RawMessage `json:"content"` // top-level, of a queue-operation line
}

// claudeBlock is one block of a message's content: the text shown, the name
// of the tool the agent called, or the text of a thinking block.
type claudeBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Name     string          `json:"name"`
	Thinking string          `json:"thinking"`
	ID       string          `json:"id"`          // of a tool_use
	ToolUse  string          `json:"tool_use_id"` // of a tool_result
	Input    json.RawMessage `json:"input"`       // of a tool_use
}

// claudeChat tails the transcript of one Claude Code process. One reader per
// process, used by the connection's loop only: no lock.
type claudeChat struct {
	home       string
	pid        int
	sessionID  string // the session being followed, "" before the first read
	transcript string // the transcript its pid file names (agentkit), "" for Claude's
	chatTail

	// queue mirrors Claude's queue of messages, oldest first: a dequeue
	// names nothing and takes the head.
	queue []queuedItem
	// delivered holds the texts that left the queue and whose delivery (an
	// attachment or a user line) is still to come: it was shown already.
	delivered map[string]int
	// sending maps a SendUserFile call without its result yet to its entry.
	sending map[string]string
	// reading maps a call that reads an image to the name of its file.
	reading map[string]string
}

// queuedItem is one message in Claude's queue. id is the entry showing it, ""
// for a task notification, which does not show. Both are empty for a message
// from the Claude app, whose text is not told yet.
type queuedItem struct {
	text string
	id   string
}

// newClaudeChat returns the reader of the Claude Code process pid, whose
// config directory is home (~/.claude in production). It reads nothing yet:
// the files may not be there when the process starts.
func newClaudeChat(home string, pid int) Source {
	return &claudeChat{home: home, pid: pid}
}

// Entries returns the last entries of the session the process runs now. The
// session file is read again every call: Claude Code writes a new one when
// the conversation is cleared or resumed, and then the transcript changes.
func (c *claudeChat) Entries() ([]Entry, bool, error) {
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
	if c.path == "" {
		c.findTranscript()
	}
	added, err := c.readNew(c.parseLine)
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
	if s.ParkedJobID != "" {
		if id := c.jobSession(s.ParkedJobID); id != "" {
			return claudeSession{SessionID: id}, nil
		}
	}
	return s, nil
}

// jobSession returns the session of a background job: the one its process
// runs now, else, that process gone, the transcript the job was named after
// (a job's name is the start of its first session). "" when neither is there.
func (c *claudeChat) jobSession(job string) string {
	files, _ := filepath.Glob(filepath.Join(c.home, "sessions", "*.json"))
	for _, f := range files {
		var s claudeSession
		data, err := os.ReadFile(f)
		if err == nil && json.Unmarshal(data, &s) == nil && s.JobID == job && s.SessionID != "" {
			return s.SessionID
		}
	}
	if strings.ContainsAny(job, `*?[\/`) {
		return ""
	}
	found, _ := filepath.Glob(filepath.Join(c.home, "projects", "*", job+"-*.jsonl"))
	if len(found) != 1 {
		return ""
	}
	return strings.TrimSuffix(filepath.Base(found[0]), ".jsonl")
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
	c.sending = nil
	c.reading = nil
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

// parseLine adds what one transcript line shows to the entries and says
// whether it did. A line that is not JSON, or of a type the phone does not
// show, gives nothing: it is skipped, not an error. Claude Code writes
// whatever it likes in there while it works.
func (c *claudeChat) parseLine(line []byte, offset int64) bool {
	if c.skips(line) {
		return false
	}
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
			prompt := promptText(l.Attachment.Prompt)
			if prompt == "" {
				return false
			}
			if shown, changed := c.takeDelivery(prompt); shown {
				return changed // already shown by the enqueue
			}
			c.add(Entry{ID: l.UUID, Role: "user", Text: Clip(prompt)})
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

	blockIdx, sent := 0, false
	var results []string // the calls whose results the line holds
	for _, b := range content {
		switch b.Type {
		case "text":
			if l.Type == "user" && isClaudeCommand(b.Text) {
				continue // a slash command, not something the user typed
			}
			if l.Message.Model == "<synthetic>" && strings.TrimSpace(b.Text) == "No response requested." {
				continue // written by Claude Code on taking up a cut turn
			}
			c.add(Entry{ID: blockID(l.UUID, blockIdx), Role: l.Type, Text: Clip(b.Text)})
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
			c.add(Entry{ID: blockID(l.UUID, blockIdx), Role: "assistant", Text: Clip(t)})
			blockIdx++
		case "tool_use":
			id := blockID(l.UUID, blockIdx)
			c.add(Entry{ID: id, Role: "tool", Text: b.Name})
			blockIdx++
			c.noteReading(b)
			if b.Name == sendFileTool && b.ID != "" {
				if c.sending == nil {
					c.sending = make(map[string]string)
				}
				c.sending[b.ID] = id
			}
		case "tool_result":
			if l.Type != "user" {
				continue
			}
			id, ok := c.sending[b.ToolUse]
			if !ok {
				results = append(results, b.ToolUse)
				continue
			}
			delete(c.sending, b.ToolUse)
			sent = c.showSent(id, l.ToolUseResult) || sent
		default:
			// Anything else stays out.
		}
	}
	if len(results) > 0 && c.showSeen(l, results, line, offset) {
		return true
	}
	// Not the length: at Max, an entry in pushes one out.
	return blockIdx > 0 || sent
}

// showSent turns the tool entry id into the files its call sent. It says
// whether the entry list changed: a call that failed stays a tool's name.
func (c *claudeChat) showSent(id string, result json.RawMessage) bool {
	caption, m := sentFiles(result)
	if m == nil {
		return false
	}
	for i := range c.list {
		if c.list[i].ID == id {
			c.list[i] = Entry{ID: id, Role: "media", Text: Clip(caption), Media: m}
			return true
		}
	}
	return false
}

// skips tells, without parsing it, a line that shows nothing: Claude's copies
// of its requests, and the results of tools other than SendUserFile, but for images. They
// make most of a transcript. A quote inside a text is escaped, so these
// marks are only ever the line's own keys.
func (c *claudeChat) skips(line []byte) bool {
	if bytes.HasPrefix(line, []byte(`{"type":"api-request`)) {
		return true
	}
	if !bytes.Contains(line, []byte(`"toolUseResult":`)) {
		return false
	}
	if bytes.Contains(line, imageMark) {
		return false
	}
	for id := range c.sending {
		if bytes.Contains(line, []byte(id)) {
			return false
		}
	}
	return true
}

// promptText is the text of a queued prompt, a string or blocks.
func promptText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// queueOp follows Claude's queue: an enqueue shows the message at once, as
// queued; a dequeue (the head) or a remove (by its text) takes it out, and
// the entry no longer shows as queued. A task notification is in the queue
// too, so that a dequeue takes the right one, but it never shows.
func (c *claudeChat) queueOp(l claudeLine) bool {
	switch l.Operation {
	case "enqueue":
		if len(l.Content) == 0 {
			// Sent from the Claude app: its text comes with the delivery.
			c.queue = append(c.queue, queuedItem{})
			return false
		}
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
		c.add(Entry{ID: id, Role: "user", Text: Clip(text), Queued: true})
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
		// Not one whose text is known: the oldest of the others.
		if i := slices.Index(c.queue, queuedItem{}); i >= 0 {
			c.queue = slices.Delete(c.queue, i, i+1)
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

// isClaudeCommand reports whether s is a command Claude Code wrote in place
// of the user's message (<command-name>, <local-command-...>), which the
// phone has no use for.
func isClaudeCommand(s string) bool {
	return strings.HasPrefix(s, "<command-") || strings.HasPrefix(s, "<local-command")
}

// Clip cuts s to at most 64 KiB on a rune boundary: the
// phone shows it as markdown and must not get half a character.
func Clip(s string) string {
	if len(s) <= textMax {
		return s
	}
	i := textMax
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}
