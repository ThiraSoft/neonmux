package agentchat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Codex TUIs can share one app server, including its open rollout files.
// Resolve the pane's OSC title against the latest name of each thread.
type codexChat struct {
	chatTail
	home      string
	title     func() string
	indexTime time.Time
	indexSize int64
	names     map[string]string
	thread    string
	usage     Usage    // of thread, as last written
	viewed    []string // names of the images looked at whose content is to come
}

// newCodexChat returns the reader of a Codex TUI whose terminal title is
// given by title, in the Codex home home.
func newCodexChat(home string, title func() string) Source {
	return &codexChat{home: home, title: title}
}

var codexID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

func (c *codexChat) resolve() (string, error) {
	title := strings.TrimSpace(c.title())
	if title == "" || c.home == "" {
		return "", errors.New("waiting for Codex thread title")
	}
	index := filepath.Join(c.home, "session_index.jsonl")
	st, err := os.Stat(index)
	if err != nil {
		return "", err
	}
	if c.names == nil || !st.ModTime().Equal(c.indexTime) || st.Size() != c.indexSize {
		f, err := os.Open(index)
		if err != nil {
			return "", err
		}
		defer f.Close()
		names := map[string]string{}
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			var row struct {
				ID   string
				Name string `json:"thread_name"`
			}
			if json.Unmarshal(scan.Bytes(), &row) == nil && codexID.MatchString(row.ID) {
				names[row.ID] = row.Name
			}
		}
		if err := scan.Err(); err != nil {
			return "", err
		}
		c.names, c.indexTime, c.indexSize = names, st.ModTime(), st.Size()
	}
	var id string
	for key, name := range c.names {
		if name != "" && (title == name || strings.HasPrefix(title, name+" | ")) {
			if id != "" {
				return "", errors.New("multiple Codex threads with this title")
			}
			id = key
		}
	}
	if id == "" {
		return "", errors.New("waiting for matching Codex thread title")
	}
	return id, nil
}

func (c *codexChat) Entries() ([]Entry, bool, error) {
	id, err := c.resolve()
	if err != nil {
		return nil, false, err
	}
	switched := id != c.thread
	if switched {
		paths, err := filepath.Glob(filepath.Join(c.home, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
		if err != nil {
			return nil, false, err
		}
		if len(paths) != 1 {
			return nil, false, errors.New("no unique Codex transcript")
		}
		c.chatTail = chatTail{path: paths[0]}
		c.thread = id
		c.usage = Usage{}
		c.viewed = nil
	}
	changed, err := c.readNew(c.parseLine)
	return c.list, changed || switched, err
}

// Read messages from public events and tool names from calls only. A call
// can produce several execution events, which would duplicate it here.
func (c *codexChat) parseLine(line []byte, offset int64) bool {
	var event struct {
		Type    string
		Payload struct {
			Type, Message, Name string
			Item                struct {
				Type    string
				Content []struct{ Type, Text string }
				Kind    string
				Saved   string `json:"savedPath"`
				Path    string
			}
		}
	}
	if json.Unmarshal(line, &event) != nil {
		return false
	}
	p := event.Payload
	if event.Type == "response_item" {
		var name string
		switch p.Type {
		case "function_call", "custom_tool_call":
			name = p.Name
		case "web_search_call":
			name = "web_search"
		case "image_generation_call":
			name = "image_generation"
		case "local_shell_call":
			name = "local_shell"
		case "function_call_output", "custom_tool_call_output":
			if !bytes.Contains(line, []byte(`"input_image"`)) {
				return false
			}
			m := seenImages(c.path, line, offset, c.viewed)
			c.viewed = nil
			if m == nil {
				return false
			}
			c.add(Entry{ID: fmt.Sprintf("%s:%d", c.thread, offset), Role: "seen", Media: m})
			return true
		}
		if strings.TrimSpace(name) == "" {
			return false
		}
		c.add(Entry{ID: fmt.Sprintf("%s:%d", c.thread, offset), Role: "tool", Text: Clip(name)})
		return true
	}
	if event.Type != "event_msg" {
		return false
	}
	role, body := "", p.Message
	switch p.Type {
	case "token_count":
		c.usage.addCodex(line)
		return false
	case "user_message":
		role = "user"
	case "agent_message":
		role = "assistant"
	case "item_completed":
		switch p.Item.Type {
		case "UserMessage":
			role = "user"
		case "AgentMessage":
			role = "assistant"
		case "ImageView":
			c.viewed = append(c.viewed, filepath.Base(p.Item.Path))
			return false
		case "Extension":
			if p.Item.Kind != "image_gen.generation" || !filepath.IsAbs(p.Item.Saved) {
				return false
			}
			c.add(Entry{ID: fmt.Sprintf("%s:%d", c.thread, offset), Role: "media",
				Media: &Media{Files: []File{newFile(p.Item.Saved, "", 0)}}})
			return true
		default:
			return false
		}
		var parts []string
		for _, part := range p.Item.Content {
			if strings.EqualFold(part.Type, "text") {
				parts = append(parts, part.Text)
			}
		}
		body = strings.Join(parts, "\n")
	default:
		return false
	}
	if strings.TrimSpace(body) == "" {
		return false
	}
	c.add(Entry{ID: fmt.Sprintf("%s:%d", c.thread, offset), Role: role, Text: Clip(body)})
	return true
}
