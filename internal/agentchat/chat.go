package remote

// ChatEntry is one message of an agent conversation, as the phone shows it.
type ChatEntry struct {
	ID   string `json:"id"`   // stable within the conversation
	Role string `json:"role"` // "user", "assistant" or "tool"
	Text string `json:"text"` // markdown for user and assistant, the tool name for tool
	// Queued: a user message waiting in the agent's queue, not delivered yet.
	Queued bool `json:"queued,omitempty"`
}

// ChatSource follows one agent session and returns its last entries.
type ChatSource interface {
	// Entries returns the last entries, at most chatMax, oldest first.
	// changed is false when nothing new was read since the last call.
	Entries() (list []ChatEntry, changed bool, err error)
}

// chatSources maps a foreground process name to the constructor of its
// reader. agentkit writes its transcripts in Claude Code's layout and shape:
// the same reader follows it, in its own directory.
var chatSources = map[string]func(*Remote, string, int) ChatSource{
	"claude":   func(r *Remote, _ string, pid int) ChatSource { return newClaudeChat(r.chatHome, pid) },
	"agentkit": func(r *Remote, _ string, pid int) ChatSource { return newClaudeChat(r.agentkitHome, pid) },
	"codex":    newCodexChat,
}

// chatSource returns the reader of the agent name running as pid, in the
// directory that agent keeps its sessions in.
func (r *Remote) chatSource(name string, pid int, pane string) ChatSource {
	return chatSources[name](r, pane, pid)
}

// HasChat reports whether the phone can read the conversation of a
// foreground program of that name.
func HasChat(name string) bool {
	_, ok := chatSources[name]
	return ok
}

const (
	chatMax     = 40       // entries kept
	chatTextMax = 64 << 10 // bytes of one entry's text
	chatTailMax = 8 << 20  // bytes read at most from the end of a transcript on the first read
)
