package remote

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThiraSoft/neonmux/internal/voice"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
	"github.com/ThiraSoft/neonmux/vt"
)

func TestCodexReaderAndVoice(t *testing.T) {
	if !agentchat.Has("codex") {
		t.Fatal("missing Codex reader")
	}
	dir := t.TempDir()
	day := filepath.Join(dir, "sessions", "2026", "12", "16")
	if err := os.MkdirAll(day, 0700); err != nil {
		t.Fatal(err)
	}
	const first = "01234567-aaaa-bbbb-cccc-123456789012"
	const second = "01234567-aaaa-bbbb-cccc-123456789013"
	index := filepath.Join(dir, "session_index.jsonl")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	names := `{"id":"` + first + `","thread_name":"Lecture"}
{"id":"` + second + `","thread_name":"Audio"}
`
	write(index, names)
	path := filepath.Join(day, "rollout-date-"+first+".jsonl")
	history := `{"type":"response_item","payload":{"type":"message","role":"user"}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"Bonjour"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Reasoning","content":[{"type":"Text","text":"private"}]}}}
{"type":"event_msg","payload":{"type":"agent_message","message":"**Bonjour**"}}
`
	write(path, history)
	h := newFakeHost()
	h.fg = map[string]string{"p": "codex"}
	h.pids = map[string]int{"p": 42}
	term := vt.New(80, 24, 100)
	h.terms["p"] = term
	setTitle := func(name string) { _, _ = term.Write([]byte("\x1b]2;" + name + " | project\x07")) }
	setTitle("Lecture")
	r, client := startAuthed(t, h)
	r.chatDirs.Codex = dir
	client.writeMsg(t, wReading, ReadingMsg{Pane: "p", On: true})
	if m := readChat(t, client); len(m.Entries) != 2 || m.Error != "" {
		t.Fatal(m)
	}
	c := r.chatSource("codex", 42, "p")
	list, changed := entriesOf(t, c)
	if !changed || len(list) != 2 || list[0].Role != "user" || list[1].Text != "**Bonjour**" {
		t.Fatal(list)
	}
	out := newSayOut()
	f := voice.NewFollower(voice.Deps{
		Host:   h,
		Open:   func(string, int) agentchat.Source { return c },
		Speech: &recordSpeech{},
	}, "p")
	defer f.Close()
	f.Attach(out)
	f.Poll()
	history += `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"private"}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution"}}}
{"type":"response_item","payload":{"type":"custom_tool_call_output","output":"private"}}
{"type":"response_item","payload":{"type":"function_call","name":"apply_patch","arguments":"private"}}
{"type":"response_item","payload":{"type":"web_search_call","action":{"query":"private"}}}
`
	write(path, history)
	f.Poll()
	m := readChat(t, client)
	if len(m.Entries) != 5 {
		t.Fatal(m)
	}
	for i, name := range []string{"exec", "apply_patch", "web_search"} {
		if e := m.Entries[i+2]; e.Role != "tool" || e.Text != name {
			t.Fatal(e)
		}
	}
	reply := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"Text","text":"Avant.\n| table |\nAprès."}]}}}`
	write(path, history+reply)
	if _, changed := entriesOf(t, c); changed {
		t.Fatal("partial line delivered")
	}
	write(path, history+reply+"\n")
	f.Poll()
	if got := out.wait(t, 2); got[0] != "Avant." || got[1] != "Après." {
		t.Fatal(got)
	}
	write(filepath.Join(day, "rollout-date-"+second+".jsonl"), history)
	setTitle("Audio")
	f.Poll()
	out.quiet(t, 2)
	if agentchat.Thread(c) != second {
		t.Fatal("did not switch")
	}
	write(index, names+`{"id":"`+first+`","thread_name":"Audio"}`)
	if _, _, err := c.Entries(); err == nil {
		t.Fatal("ambiguous title accepted")
	}
}

// sayOut records the sentences a follower says.
type sayOut struct {
	mu   sync.Mutex
	said []string
	cur  []byte
}

func newSayOut() *sayOut { return &sayOut{} }

func (o *sayOut) Audio(_ context.Context, a voice.Audio) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cur = append(o.cur, a.Data...)
	if a.End {
		o.said = append(o.said, strings.TrimPrefix(string(o.cur), "pcm:"))
		o.cur = nil
	}
	return nil
}
func (o *sayOut) Stop(uint32) error { return nil }
func (o *sayOut) Down() error       { return nil }

// wait returns the sentences said once n of them are, or fails.
func (o *sayOut) wait(t *testing.T, n int) []string {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		o.mu.Lock()
		if len(o.said) >= n {
			defer o.mu.Unlock()
			return slices.Clone(o.said)
		}
		o.mu.Unlock()
	}
	t.Fatalf("%d sentences said, want %d", len(o.said), n)
	return nil
}

// quiet checks that nothing more than n sentences gets said.
func (o *sayOut) quiet(t *testing.T, n int) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.said) != n {
		t.Fatalf("said %q, want %d sentences", o.said, n)
	}
}
