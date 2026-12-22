package agentchat

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// chatFixture is a Claude config directory of one process, as the tests lay
// it out: sessions/4242.json and projects/-x/S1.jsonl.
type chatFixture struct {
	t    *testing.T
	home string
}

func newChatFixture(t *testing.T) *chatFixture {
	t.Helper()
	f := &chatFixture{t: t, home: t.TempDir()}
	for _, dir := range []string{"sessions", "projects/-x"} {
		if err := os.MkdirAll(filepath.Join(f.home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.writeSession("S1")
	f.copyTranscript("S1", "basic.jsonl")
	return f
}

// writeSession points the process at sessionId.
func (f *chatFixture) writeSession(sessionID string) {
	f.t.Helper()
	data, err := json.Marshal(map[string]any{"pid": 4242, "sessionId": sessionID, "cwd": "/x"})
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(filepath.Join("sessions", "4242.json"), data)
}

// copyTranscript starts projects/-x/<name>.jsonl with a testdata file.
func (f *chatFixture) copyTranscript(name, fixture string) {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "chat", fixture))
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(filepath.Join("projects", "-x", name+".jsonl"), data)
}

// append adds s at the end of a transcript, as Claude Code does.
func (f *chatFixture) append(name, s string) {
	f.t.Helper()
	p := filepath.Join(f.home, "projects", "-x", name+".jsonl")
	data, err := os.ReadFile(p)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, append(data, s...), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// write puts data at a path under home.
func (f *chatFixture) write(rel string, data []byte) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.home, rel), data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// userLine is a user message of uuid saying text.
func userLine(uuid, text string) string {
	b, err := json.Marshal(map[string]any{
		"type": "user", "uuid": uuid, "isSidechain": false,
		"message": map[string]any{"role": "user", "content": text},
	})
	if err != nil {
		panic(err)
	}
	return string(b) + "\n"
}

// assistantLine is an assistant message of uuid whose one text block says text.
func assistantLine(uuid, text string) string {
	b, err := json.Marshal(map[string]any{
		"type": "assistant", "uuid": uuid, "isSidechain": false,
		"message": map[string]any{"id": "m_" + uuid, "role": "assistant",
			"content": []map[string]string{{"type": "text", "text": text}}},
	})
	if err != nil {
		panic(err)
	}
	return string(b) + "\n"
}

// entriesOf reads the entries of a reader, failing the test on an error.
func entriesOf(t *testing.T, c Source) ([]Entry, bool) {
	t.Helper()
	list, changed, err := c.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	return list, changed
}

// The transcript holds more than the phone shows: only the last Max, in
// order, and nothing new on the next call.
func TestClaudeChatBasic(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)

	want := []Entry{
		{ID: "u3", Role: "user", Text: "hello **there**"},
		{ID: "a2", Role: "assistant", Text: "# Title\n\nbody"},
		{ID: "a3", Role: "tool", Text: "Bash"},
	}
	list, changed := entriesOf(t, c)
	if !changed {
		t.Error("first read: changed false, want true")
	}
	if !slices.Equal(list, want) {
		t.Fatalf("entries %+v, want %+v", list, want)
	}

	again, changed := entriesOf(t, c)
	if changed {
		t.Error("second read: changed true, want false")
	}
	if !slices.Equal(again, want) {
		t.Fatalf("entries %+v, want the same %+v", again, want)
	}
}

// A line appended while the phone watches is added, once.
func TestClaudeChatAppend(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	before, _ := entriesOf(t, c)

	f.append("S1", assistantLine("a5", "later"))

	list, changed := entriesOf(t, c)
	if !changed {
		t.Error("after the append: changed false, want true")
	}
	if len(list) != len(before)+1 {
		t.Fatalf("%d entries, want %d", len(list), len(before)+1)
	}
	if last := list[len(list)-1]; last != (Entry{ID: "a5", Role: "assistant", Text: "later"}) {
		t.Errorf("last entry %+v, want the appended one", last)
	}
	if !slices.Equal(list[:len(before)], before) {
		t.Errorf("the entries before changed: %+v, want %+v", list[:len(before)], before)
	}
}

// A line half written is not read: it waits for its newline, then comes once.
func TestClaudeChatPartialLine(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	before, _ := entriesOf(t, c)

	full := userLine("u5", "half written")
	half := len(full) / 2

	f.append("S1", full[:half])
	list, changed := entriesOf(t, c)
	if changed {
		t.Error("partial line: changed true, want false")
	}
	if len(list) != len(before) {
		t.Fatalf("%d entries on a partial line, want %d", len(list), len(before))
	}

	f.append("S1", full[half:])
	list, changed = entriesOf(t, c)
	if !changed {
		t.Error("complete line: changed false, want true")
	}
	if len(list) != len(before)+1 {
		t.Fatalf("%d entries, want %d (the line read twice?)", len(list), len(before)+1)
	}
	if last := list[len(list)-1]; last != (Entry{ID: "u5", Role: "user", Text: "half written"}) {
		t.Errorf("last entry %+v, want the completed one", last)
	}
}

// A long conversation keeps its end only.
func TestClaudeChatKeepsLast(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	var b strings.Builder
	for i := range 100 {
		b.WriteString(userLine(fmt.Sprintf("u%d", i), fmt.Sprintf("m%d", i)))
	}
	f.write(filepath.Join("projects", "-x", "S1.jsonl"), []byte(b.String()))

	list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
	if len(list) != Max {
		t.Fatalf("%d entries, want the cap %d", len(list), Max)
	}
	if list[0].ID != "u60" || list[len(list)-1].ID != "u99" {
		t.Errorf("first %q last %q, want u60 and u99", list[0].ID, list[len(list)-1].ID)
	}
}

// A transcript of megabytes is read from its end only: the phone shows the
// last messages, not the whole history.
func TestClaudeChatTail(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	var b strings.Builder
	for i := range 9 * 1024 { // about 9 MiB of lines the phone does not show
		b.WriteString(fmt.Sprintf("{\"type\":\"api-request\",\"uuid\":\"r%d\",\"body\":\"%s\"}\n", i, strings.Repeat("x", 1000)))
	}
	for i := range 3 {
		b.WriteString(userLine(fmt.Sprintf("k%d", i), fmt.Sprintf("tail %d", i)))
	}
	f.write(filepath.Join("projects", "-x", "S1.jsonl"), []byte(b.String()))

	c := newClaudeChat(f.home, 4242)
	list, _ := entriesOf(t, c)
	if len(list) != 3 || list[0].ID != "k0" || list[2].ID != "k2" {
		t.Fatalf("entries %+v, want the last 3 kept lines", list)
	}
	cc, ok := c.(*claudeChat)
	if !ok {
		t.Fatalf("newClaudeChat gave %T, want *claudeChat", c)
	}
	if cc.bytesRead > tailMax {
		t.Errorf("%d bytes read on the first call, want at most %d", cc.bytesRead, tailMax)
	}
}

// One huge message is cut to what the phone carries, without breaking a
// character.
func TestClaudeChatLongText(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	text := strings.Repeat("é", 50*1024) // 100 KiB, two bytes per rune
	f.write(filepath.Join("projects", "-x", "S1.jsonl"), []byte(assistantLine("big", text)))

	list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
	if len(list) != 1 {
		t.Fatalf("%d entries, want 1", len(list))
	}
	got := list[0].Text
	if len(got) > textMax {
		t.Fatalf("%d bytes of text, want at most %d", len(got), textMax)
	}
	if !utf8.ValidString(got) {
		t.Error("text is not valid UTF-8: cut on a rune boundary")
	}
	if !strings.HasPrefix(text, got) {
		t.Error("text is not a prefix of the original")
	}
}

// A new session (after /clear) is another transcript: only its entries.
func TestClaudeChatNewSession(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	if list, _ := entriesOf(t, c); len(list) == 0 {
		t.Fatal("no entry on the first session")
	}

	f.writeSession("S2")
	f.write(filepath.Join("projects", "-x", "S2.jsonl"), []byte(userLine("n1", "after clear")))

	list, changed := entriesOf(t, c)
	if !changed {
		t.Error("new session: changed false, want true")
	}
	want := []Entry{{ID: "n1", Role: "user", Text: "after clear"}}
	if !slices.Equal(list, want) {
		t.Fatalf("entries %+v, want %+v", list, want)
	}
}

// Before Claude Code writes the session file there is nothing to show, and
// no error to report but that the file is not there yet.
func TestClaudeChatMissing(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	if err := os.Remove(filepath.Join(f.home, "sessions", "4242.json")); err != nil {
		t.Fatal(err)
	}

	list, changed, err := newClaudeChat(f.home, 4242).Entries()
	if err == nil {
		t.Fatal("no session file: no error")
	}
	if changed {
		t.Error("changed true on an error")
	}
	if len(list) != 0 {
		t.Errorf("%d entries on an error, want none", len(list))
	}
}

// Every agent the daemon knows how to read is listed here.
func TestOpenKnownAgents(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claude", "agentkit", "codex"} {
		if !Has(name) || Open(name, 1, Dirs{}, func() string { return "" }) == nil {
			t.Errorf("no reader for %s", name)
		}
	}
	if Has("bash") || Open("bash", 1, Dirs{}, nil) != nil {
		t.Error("a reader for bash")
	}
}

// An assistant line with two text blocks gives two entries with unique IDs.
func TestClaudeChatTwoBlocks(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	line := "{\"type\":\"assistant\",\"uuid\":\"a9\",\"isSidechain\":false,\"message\":{\"id\":\"m_a9\",\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"first\"},{\"type\":\"text\",\"text\":\"second\"}]}}\n"
	f.write(filepath.Join("projects", "-x", "S1.jsonl"), []byte(line))

	list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
	if len(list) != 2 {
		t.Fatalf("%d entries, want 2", len(list))
	}
	if list[0].ID != "a9" || list[1].ID != "a9#1" {
		t.Errorf("IDs %q and %q, want a9 and a9#1", list[0].ID, list[1].ID)
	}
}

// A cleared conversation whose transcript holds nothing yet still empties
// the list, and says so.
func TestClaudeChatSwitchToEmpty(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	if list, _ := entriesOf(t, c); len(list) != 3 {
		t.Fatalf("%d entries, want 3", len(list))
	}
	f.writeSession("S2")
	f.write(filepath.Join("projects", "-x", "S2.jsonl"), nil)
	list, changed := entriesOf(t, c)
	if len(list) != 0 || !changed {
		t.Fatalf("%d entries, changed %v; want none, changed", len(list), changed)
	}
}

// A message typed while Claude works is not a user line: Claude Code queues
// it and records it as an attachment of type queued_command, origin human.
// It shows as the user's; a task notification queued the same way does not.
func TestClaudeChatQueuedPrompt(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)
	f.append("S1", `{"type":"attachment","uuid":"q1","isSidechain":false,"attachment":{"type":"queued_command","prompt":"typed **meanwhile**","commandMode":"prompt","origin":{"kind":"human"},"humanTurn":true}}`+"\n")
	f.append("S1", `{"type":"attachment","uuid":"q2","isSidechain":false,"attachment":{"type":"queued_command","prompt":"<task-notification>done</task-notification>","commandMode":"task-notification","origin":{"kind":"task-notification"}}}`+"\n")
	f.append("S1", `{"type":"attachment","uuid":"q3","isSidechain":false,"attachment":{"type":"date","prompt":"not a prompt"}}`+"\n")
	f.append("S1", `{"type":"attachment","uuid":"q4","isSidechain":true,"attachment":{"type":"queued_command","prompt":"a subagent's","origin":{"kind":"human"}}}`+"\n")
	list, changed := entriesOf(t, c)
	if !changed || len(list) != 4 {
		t.Fatalf("%d entries (changed %v), want 4: %+v", len(list), changed, list)
	}
	if got, want := list[3], (Entry{ID: "q1", Role: "user", Text: "typed **meanwhile**"}); got != want {
		t.Fatalf("last entry %+v, want %+v", got, want)
	}
}

// Claude Code records a task notification delivered between two turns as a
// user line, with an origin that is not human: it is not the user's.
func TestClaudeChatSkipsNotifications(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)
	f.append("S1", `{"type":"user","uuid":"n1","isSidechain":false,"origin":{"kind":"task-notification","producer":"session-task"},"message":{"role":"user","content":"<task-notification>done</task-notification>"}}`+"\n")
	f.append("S1", `{"type":"user","uuid":"h1","isSidechain":false,"origin":{"kind":"human"},"message":{"role":"user","content":"mine"}}`+"\n")
	list, _ := entriesOf(t, c)
	if len(list) != 4 {
		t.Fatalf("%d entries, want 4: %+v", len(list), list)
	}
	if got, want := list[3], (Entry{ID: "h1", Role: "user", Text: "mine"}); got != want {
		t.Fatalf("last entry %+v, want %+v", got, want)
	}
}

// A message typed while Claude works is enqueued when it is sent and only
// delivered, as a queued_command attachment, when the tool under way is
// done: it shows from the enqueue, and its delivery adds nothing more. A task
// notification enqueued the same way stays out.
func TestClaudeChatPendingPrompt(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)
	f.append("S1", `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-11T13:00:19.000Z","content":"sent from the phone"}`+"\n")
	f.append("S1", `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-11T13:00:20.000Z","content":"<task-notification>\n<task-id>x</task-id>\n</task-notification>"}`+"\n")
	list, changed := entriesOf(t, c)
	if !changed || len(list) != 4 {
		t.Fatalf("after the enqueue: %d entries (changed %v), want 4: %+v", len(list), changed, list)
	}
	if e := list[3]; e.Role != "user" || e.Text != "sent from the phone" || e.ID == "" {
		t.Fatalf("pending entry %+v", e)
	}
	f.append("S1", `{"type":"queue-operation","operation":"remove","timestamp":"2026-12-11T13:00:30.000Z","content":"sent from the phone"}`+"\n")
	f.append("S1", `{"type":"attachment","uuid":"q9","isSidechain":false,"attachment":{"type":"queued_command","prompt":"sent from the phone","origin":{"kind":"human"}}}`+"\n")
	if list, _ = entriesOf(t, c); len(list) != 4 {
		t.Fatalf("after the delivery: %d entries, want still 4: %+v", len(list), list)
	}
	f.append("S1", `{"type":"attachment","uuid":"q10","isSidechain":false,"attachment":{"type":"queued_command","prompt":"never enqueued here","origin":{"kind":"human"}}}`+"\n")
	if list, _ = entriesOf(t, c); len(list) != 5 || list[4].ID != "q10" {
		t.Fatalf("a delivery with no enqueue seen: %+v", list)
	}
}

// A message enqueued shows as queued until it leaves the queue, whichever way
// it does: absorbed in the turn (remove, then the attachment) or taken at the
// end of it (dequeue, then a plain user line). A dequeue names nothing: it
// takes the head, a task notification included. The user line that follows a
// dequeue is the same message and does not show it twice.
func TestClaudeChatQueuedState(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)
	op := func(kind, ts, content string) {
		line := fmt.Sprintf(`{"type":"queue-operation","operation":%q,"timestamp":%q`, kind, ts)
		if content != "" {
			b, _ := json.Marshal(content)
			line += `,"content":` + string(b)
		}
		f.append("S1", line+"}\n")
	}
	queued := func(list []Entry) []string {
		var out []string
		for _, e := range list {
			if e.Queued {
				out = append(out, e.Text)
			}
		}
		return out
	}

	op("enqueue", "T1", "<task-notification>x</task-notification>")
	op("enqueue", "T2", "first")
	op("enqueue", "T3", "second")
	list, _ := entriesOf(t, c)
	if got := queued(list); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("queued %q, want first and second", got)
	}

	// The head is the notification: the dequeue takes it, not "first".
	op("dequeue", "T4", "")
	if list, _ := entriesOf(t, c); !slices.Equal(queued(list), []string{"first", "second"}) {
		t.Fatalf("after the notification's dequeue: queued %q", queued(list))
	}

	// "second" is absorbed mid-turn: no longer queued, and its attachment
	// adds nothing.
	op("remove", "T5", "second")
	f.append("S1", `{"type":"attachment","uuid":"a2","attachment":{"type":"queued_command","prompt":"second","origin":{"kind":"human"}}}`+"\n")
	list, changed := entriesOf(t, c)
	if !changed || !slices.Equal(queued(list), []string{"first"}) {
		t.Fatalf("after the remove: queued %q (changed %v)", queued(list), changed)
	}
	n := len(list)

	// "first" is dequeued at the end of the turn, then written as a user line.
	op("dequeue", "T6", "")
	f.append("S1", `{"type":"user","uuid":"u1","message":{"role":"user","content":"first"}}`+"\n")
	list, changed = entriesOf(t, c)
	if !changed || len(queued(list)) != 0 || len(list) != n {
		t.Fatalf("after the dequeue: queued %q, %d entries (want %d, changed %v): %+v", queued(list), len(list), n, changed, list)
	}

	// Sent while Claude waits: enqueue, dequeue and the user line at once.
	op("enqueue", "T7", "idle")
	op("dequeue", "T8", "")
	f.append("S1", `{"type":"user","uuid":"u2","message":{"role":"user","content":"idle"}}`+"\n")
	list, _ = entriesOf(t, c)
	if len(list) != n+1 || list[n].Text != "idle" || list[n].Queued {
		t.Fatalf("a message sent while idle: %+v", list[n-1:])
	}

	// The same text typed again later is a new message.
	f.append("S1", `{"type":"user","uuid":"u3","message":{"role":"user","content":"idle"}}`+"\n")
	if list, _ = entriesOf(t, c); len(list) != n+2 {
		t.Fatalf("the same text again: %d entries, want %d", len(list), n+2)
	}
}

// Once the list holds Max entries, a new one pushes the oldest out: the
// length stays the same, and the reader must still say it changed. It did
// not, and the phone stopped following a long conversation.
func TestClaudeChatFullStillChanges(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	var b strings.Builder
	for i := range 50 {
		b.WriteString(userLine(fmt.Sprintf("u%d", i), fmt.Sprintf("m%d", i)))
	}
	f.write(filepath.Join("projects", "-x", "S1.jsonl"), []byte(b.String()))
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)
	f.append("S1", assistantLine("a50", "new"))
	list, changed := entriesOf(t, c)
	if !changed || len(list) != Max || list[len(list)-1].ID != "a50" {
		t.Fatalf("changed %v, %d entries, last %+v", changed, len(list), list[len(list)-1])
	}
}

// Claude Code sometimes writes a reply only as a thinking block that holds
// it, the thinking it really did being written empty (its signature only):
// a thinking with text shows as the assistant's, an empty one does not.
func TestClaudeChatThinkingReply(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	f.write(filepath.Join("projects", "-x", "S1.jsonl"), []byte(
		"{\"type\":\"assistant\",\"uuid\":\"a1\",\"isSidechain\":false,\"message\":{\"id\":\"m1\",\"role\":\"assistant\",\"content\":[{\"type\":\"thinking\",\"thinking\":\"\",\"signature\":\"c2ln\"}]}}\n"+
			"{\"type\":\"assistant\",\"uuid\":\"a2\",\"isSidechain\":false,\"message\":{\"id\":\"m2\",\"role\":\"assistant\",\"content\":[{\"type\":\"thinking\",\"thinking\":\" \\n\",\"signature\":\"c2ln\"}]}}\n"+
			"{\"type\":\"assistant\",\"uuid\":\"a3\",\"isSidechain\":false,\"message\":{\"id\":\"m3\",\"role\":\"assistant\",\"content\":[{\"type\":\"thinking\",\"thinking\":\"Le CPU vient du modèle. \",\"signature\":\"c2ln\"}]}}\n"+
			"{\"type\":\"assistant\",\"uuid\":\"a4\",\"isSidechain\":false,\"message\":{\"id\":\"m3\",\"role\":\"assistant\",\"content\":[{\"type\":\"tool_use\",\"id\":\"t1\",\"name\":\"Bash\",\"input\":{}}]}}\n"))

	want := []Entry{
		{ID: "a3", Role: "assistant", Text: "Le CPU vient du modèle."},
		{ID: "a4", Role: "tool", Text: "Bash"},
	}
	list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
	if !slices.Equal(list, want) {
		t.Fatalf("entries %+v, want %+v", list, want)
	}
}

// agentkit names its transcript in its pid file, wherever it lies (a file
// given with -session): the reader follows that file, missing until the
// first message is written.
func TestClaudeChatNamedTranscript(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	elsewhere := filepath.Join(t.TempDir(), "task.jsonl")
	data, _ := json.Marshal(map[string]any{"pid": 4242, "sessionId": "K1", "transcript": elsewhere})
	f.write(filepath.Join("sessions", "4242.json"), data)
	c := newClaudeChat(f.home, 4242)
	if list, changed := entriesOf(t, c); len(list) != 0 || !changed {
		t.Fatalf("a transcript not written yet: %d entries, changed %v; want none, changed", len(list), changed)
	}
	line := `{"type":"system","uuid":"s0","agentkit":{"role":"system","content":"s"}}` + "\n" +
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"go"},"agentkit":{"role":"user","content":"go"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"Let me look."},{"type":"tool_use","id":"1","name":"look","input":{}}]}}` + "\n" +
		`{"type":"user","uuid":"t1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"1","content":"seen"}]}}` + "\n" +
		`{"type":"truncate","length":2}` + "\n"
	if err := os.WriteFile(elsewhere, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{ID: "u1", Role: "user", Text: "go"},
		{ID: "a1", Role: "assistant", Text: "Let me look."},
		{ID: "a1#1", Role: "tool", Text: "look"},
	}
	list, _ := entriesOf(t, c)
	if !slices.Equal(list, want) {
		t.Fatalf("entries %+v, want %+v", list, want)
	}
	if !Has("agentkit") {
		t.Error("Has(agentkit) is false")
	}
}

// Claude Code writes "No response requested." as a synthetic reply when it
// takes up a turn that was cut: it stays out. Its other synthetic messages
// (a limit reached) show.
func TestClaudeChatSkipsNoResponse(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	f.write(filepath.Join("projects", "-x", "S1.jsonl"), []byte(
		`{"type":"assistant","uuid":"a1","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"No response requested."}]}}`+"\n"+
			`{"type":"assistant","uuid":"a2","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your 5-hour limit"}]}}`+"\n"+
			`{"type":"assistant","uuid":"a3","message":{"model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"No response requested."}]}}`+"\n"))
	want := []Entry{
		{ID: "a2", Role: "assistant", Text: "You've hit your 5-hour limit"},
		{ID: "a3", Role: "assistant", Text: "No response requested."},
	}
	list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
	if !slices.Equal(list, want) {
		t.Fatalf("entries %+v, want %+v", list, want)
	}
}

// A session whose transcript is not written yet (nothing said) is an empty
// conversation, not an error, and its first message shows once written.
func TestClaudeChatTranscriptLater(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	f.writeSession("S3")
	c := newClaudeChat(f.home, 4242)
	if list, changed := entriesOf(t, c); len(list) != 0 || !changed {
		t.Fatalf("%d entries, changed %v; want none, changed", len(list), changed)
	}
	f.write(filepath.Join("projects", "-x", "S3.jsonl"), []byte(userLine("u9", "first")))
	list, changed := entriesOf(t, c)
	if len(list) != 1 || list[0].Text != "first" || !changed {
		t.Fatalf("entries %+v, changed %v", list, changed)
	}
}

// A conversation sent to the background goes on in another process, which has
// its own session: the pane's process only names the job. The phone follows
// it there, and comes back when the pane's process has a session of its own.
func TestClaudeChatParked(t *testing.T) {
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)

	f.write("projects/-x/0064275a-9e68.jsonl", []byte(userLine("j1", "in the background")))
	f.write("sessions/4243.json", []byte(`{"pid":4243,"sessionId":"0064275a-9e68","jobId":"0064275a"}`))
	f.write("sessions/4244.json", []byte(`{"pid":4244,"sessionId":"652a447f-0ec8","jobId":"652a447f"}`))
	f.write("sessions/4245.json", []byte(`not json`))
	f.write("sessions/4242.json", []byte(`{"pid":4242,"sessionId":"S1","parkedJobId":"0064275a"}`))
	list, changed := entriesOf(t, c)
	if !changed || len(list) != 1 || list[0].Text != "in the background" {
		t.Fatalf("parked: changed %v, entries %+v", changed, list)
	}
	f.append("0064275a-9e68", assistantLine("j2", "answered there"))
	if list, _ = entriesOf(t, c); len(list) != 2 || list[1].Text != "answered there" {
		t.Fatalf("parked, one more message: %+v", list)
	}

	// The job's process is gone: its conversation stays on the phone.
	if err := os.Remove(filepath.Join(f.home, "sessions", "4243.json")); err != nil {
		t.Fatal(err)
	}
	if list, _ = entriesOf(t, c); len(list) != 2 {
		t.Fatalf("job over: %+v", list)
	}

	f.writeSession("S1")
	if list, _ = entriesOf(t, c); len(list) == 0 || list[0].ID == "j1" {
		t.Fatalf("back to the pane's own session: %+v", list)
	}
}

// A job nothing is known of leaves the pane's own conversation.
func TestClaudeChatParkedUnknown(t *testing.T) {
	f := newChatFixture(t)
	f.write("sessions/4242.json", []byte(`{"pid":4242,"sessionId":"S1","parkedJobId":"ffffffff"}`))
	if list, _ := entriesOf(t, newClaudeChat(f.home, 4242)); len(list) == 0 {
		t.Fatal("no entries")
	}
}
