package remote

// ChatEntry is one message of an agent conversation, as the phone shows it.
type ChatEntry struct {
	ID   string `json:"id"`   // the transcript line's uuid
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
var chatSources = map[string]func(home string, pid int) ChatSource{"claude": newClaudeChat, "agentkit": newClaudeChat}

// chatSource returns the reader of the agent name running as pid, in the
// directory that agent keeps its sessions in.
func (r *Remote) chatSource(name string, pid int) ChatSource {
	home := r.chatHome
	if name == "agentkit" {
		home = r.agentkitHome
	}
	return chatSources[name](home, pid)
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
