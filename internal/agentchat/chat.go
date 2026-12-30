// Package agentchat reads the conversation of a coding agent running in a
// terminal (Claude Code, agentkit, Codex, Gemini's Antigravity CLI) from the files the agent writes,
// without asking the agent anything. The phone's reading view and the voice
// followers use it.
package agentchat

import (
	"os"
	"path/filepath"
)

// Entry is one message of an agent conversation.
type Entry struct {
	ID   string `json:"id"`   // stable within the conversation
	Role string `json:"role"` // "user", "assistant", "tool", "media" (files sent, Text their caption) or "seen" (images the agent looked at)
	Text string `json:"text"` // markdown for user and assistant, the tool name for tool
	// Queued: a user message waiting in the agent's queue, not delivered yet.
	Queued bool `json:"queued,omitempty"`
	// Media: the files of a media or seen entry, or those an assistant message links to.
	Media *Media `json:"media,omitempty"`
}

// Source follows one agent session and returns its last entries.
type Source interface {
	// Entries returns the last entries, at most Max besides the tool calls and images seen,
	// oldest first.
	// changed is false when nothing new was read since the last call.
	Entries() (list []Entry, changed bool, err error)
}

const (
	Max      = 40       // messages and files kept
	maxTools = 400      // tool calls kept among them
	maxSeen  = 60       // tool results with images kept among them
	textMax  = 64 << 10 // bytes of one entry's text
	tailMax  = 64 << 20 // bytes read at most from the end of a transcript on the first read: tool results fill most of it
)

// Dirs are the directories the agents keep their sessions in.
type Dirs struct {
	Claude   string // Claude Code's config directory
	Agentkit string // agentkit's, in Claude Code's layout
	Codex    string // Codex's home
	Gemini   string // Antigravity CLI's
}

// DefaultDirs returns the directories the agents use: $CLAUDE_CONFIG_DIR,
// $AGENTKIT_HOME and $CODEX_HOME when set, else ~/.claude, ~/.agentkit and
// ~/.codex. An empty home (no home directory known) simply reads nothing.
func DefaultDirs() Dirs {
	home, _ := os.UserHomeDir()
	dir := func(env, name string) string {
		if d := os.Getenv(env); d != "" {
			return d
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, name)
	}
	gemini := ""
	if home != "" {
		gemini = filepath.Join(home, ".gemini", "antigravity-cli")
	}
	return Dirs{
		Claude:   dir("CLAUDE_CONFIG_DIR", ".claude"),
		Agentkit: dir("AGENTKIT_HOME", ".agentkit"),
		Codex:    dir("CODEX_HOME", ".codex"),
		Gemini:   gemini,
	}
}

// Has reports whether the conversation of a foreground program of that name
// can be read.
func Has(name string) bool {
	switch name {
	case "claude", "agentkit", "codex", "agy":
		return true
	}
	return false
}

// Open returns the reader of the agent name running as pid, nil for a
// program Has refuses. title gives the terminal's title: Codex names its
// thread there. agentkit writes its transcripts in Claude Code's layout and
// shape: the same reader follows it, in its own directory.
func Open(name string, pid int, dirs Dirs, title func() string) Source {
	switch name {
	case "claude":
		return newClaudeChat(dirs.Claude, pid)
	case "agentkit":
		return newClaudeChat(dirs.Agentkit, pid)
	case "codex":
		return newCodexChat(dirs.Codex, title)
	case "agy":
		return newGeminiChat(dirs.Gemini, pid)
	}
	return nil
}

// Thread is the Codex thread a reader follows, "" for another agent or
// before it is known. Resuming another thread keeps the Codex process.
func Thread(s Source) string {
	if c, ok := s.(*codexChat); ok {
		return c.thread
	}
	return ""
}
