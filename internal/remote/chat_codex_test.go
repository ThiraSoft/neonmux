package remote

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ThiraSoft/neonmux/vt"
)

func TestCodexReaderAndVoice(t *testing.T) {
	if !HasChat("codex") {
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
	t.Setenv("CODEX_HOME", dir)
	h := newFakeHost()
	h.fg = map[string]string{"p": "codex"}
	h.pids = map[string]int{"p": 42}
	term := vt.New(80, 24, 100)
	h.terms["p"] = term
	setTitle := func(name string) { _, _ = term.Write([]byte("\x1b]2;" + name + " | project\x07")) }
	setTitle("Lecture")
	r, client := startAuthed(t, h)
	client.writeMsg(t, wReading, ReadingMsg{Pane: "p", On: true})
	if m := readChat(t, client); len(m.Entries) != 2 || m.Error != "" {
		t.Fatal(m)
	}
	c := r.chatSource("codex", 42, "p").(*codexChat)
	list, changed := entriesOf(t, c)
	if !changed || len(list) != 2 || list[0].Role != "user" || list[1].Text != "**Bonjour**" {
		t.Fatal(list)
	}
	g := newFollowRig(t)
	g.f.deps.host = h
	g.f.chat = c
	g.f.poll()
	history += `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"private"}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution"}}}
{"type":"response_item","payload":{"type":"custom_tool_call_output","output":"private"}}
{"type":"response_item","payload":{"type":"function_call","name":"apply_patch","arguments":"private"}}
{"type":"response_item","payload":{"type":"web_search_call","action":{"query":"private"}}}
`
	write(path, history)
	g.f.poll()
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
	g.f.poll()
	if got := g.out.wait(t, 2); got[0] != "Avant." || got[1] != "Après." {
		t.Fatal(got)
	}
	write(filepath.Join(day, "rollout-date-"+second+".jsonl"), history)
	setTitle("Audio")
	g.f.poll()
	g.out.quiet(t, 2)
	if c.thread != second {
		t.Fatal("did not switch")
	}
	write(index, names+`{"id":"`+first+`","thread_name":"Audio"}`)
	if _, _, err := c.Entries(); err == nil {
		t.Fatal("ambiguous title accepted")
	}
}
