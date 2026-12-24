package remote

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
)

// startChatConn gives a connection whose pane k1 runs Claude Code process
// 4242, and its Claude config directory laid out by newChatFixture. The
// host is set before the connection starts, chatDirs once it did.
func startChatConn(t *testing.T, f *chatFixture) (*Remote, *testClient) {
	t.Helper()
	h := newFakeHost()
	h.fg = map[string]string{"k1": "claude"}
	h.pids = map[string]int{"k1": 4242}
	r, client := startAuthed(t, h)
	r.chatDirs.Claude = f.home
	return r, client
}

// noChatFor fails when a Chat arrives within d; the other message types are
// left alone. The deadline is cleared afterwards.
func noChatFor(t *testing.T, c *testClient, d time.Duration) {
	t.Helper()
	conn, ok := c.rw.(net.Conn)
	if !ok {
		t.Fatalf("the test client's stream is %T, not a net.Conn", c.rw)
	}
	if err := conn.SetReadDeadline(time.Now().Add(d)); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	for {
		typ, payload, err := readFrame(c.rw)
		if err != nil {
			if netErr, is := err.(net.Error); is && netErr.Timeout() {
				return // nothing came
			}
			t.Fatalf("readFrame: %v", err)
		}
		if typ == wChat {
			t.Fatalf("a Chat arrived while none was wanted: %s", payload)
		}
	}
}

// readChat reads the next Chat, failing on an Error first.
func readChat(t *testing.T, c *testClient) ChatMsg {
	t.Helper()
	var m ChatMsg
	if err := json.Unmarshal(readUntil(t, c, wChat, wError), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Reading on a pane running Claude Code sends its conversation at once.
func TestChatOnSendsEntries(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	_, client := startChatConn(t, f)

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	m := readChat(t, client)
	if m.Pane != "k1" {
		t.Errorf("pane %q, want k1", m.Pane)
	}
	if m.Error != "" {
		t.Errorf("error %q, want none", m.Error)
	}
	want := []agentchat.Entry{
		{ID: "u3", Role: "user", Text: "hello **there**"},
		{ID: "a2", Role: "assistant", Text: "# Title\n\nbody"},
		{ID: "a3", Role: "tool", Text: "Bash"},
	}
	if len(m.Entries) != len(want) {
		t.Fatalf("%d entries %+v, want %+v", len(m.Entries), m.Entries, want)
	}
	for i := range want {
		if m.Entries[i] != want[i] {
			t.Errorf("entry %d %+v, want %+v", i, m.Entries[i], want[i])
		}
	}
}

// What the agent writes while the phone reads reaches it.
func TestChatFollowsAppend(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	_, client := startChatConn(t, f)

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	first := readChat(t, client)
	if len(first.Entries) != 3 {
		t.Fatalf("%d entries to start with, want 3", len(first.Entries))
	}

	f.append("S1", assistantLine("a5", "later"))
	m := readChat(t, client)
	if len(m.Entries) != 4 {
		t.Fatalf("%d entries after the append, want 4", len(m.Entries))
	}
	if last := m.Entries[len(m.Entries)-1]; last != (agentchat.Entry{ID: "a5", Role: "assistant", Text: "later"}) {
		t.Errorf("last entry %+v, want the appended one", last)
	}
}

// A new session in the same process (/clear) is another conversation: only
// its entries are shown.
func TestChatNewSession(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	_, client := startChatConn(t, f)

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	readChat(t, client)

	f.writeSession("S2")
	f.write("projects/-x/S2.jsonl", []byte(userLine("n1", "after clear")))

	m := readChat(t, client)
	want := []agentchat.Entry{{ID: "n1", Role: "user", Text: "after clear"}}
	if len(m.Entries) != len(want) || m.Entries[0] != want[0] {
		t.Fatalf("entries %+v, want %+v", m.Entries, want)
	}
	if m.Error != "" {
		t.Errorf("error %q, want none", m.Error)
	}
}

// Off stops the polling: what the agent writes afterwards goes nowhere.
func TestChatOff(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	_, client := startChatConn(t, f)

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	readChat(t, client)

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: false})
	f.append("S1", assistantLine("a6", "unread"))
	noChatFor(t, client, 2500*time.Millisecond)
}

// The agent leaving the pane ends the reading, once told why.
func TestChatForegroundGone(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	h := newFakeHost()
	h.fg = map[string]string{"k1": "claude"}
	h.pids = map[string]int{"k1": 4242}
	r, client := startAuthed(t, h)
	r.chatDirs.Claude = f.home

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	readChat(t, client)

	h.mu.Lock()
	h.fg["k1"] = "zsh"
	h.mu.Unlock()

	m := readChat(t, client)
	if m.Error == "" {
		t.Error("no error once the agent left, want one")
	}
	if len(m.Entries) != 0 {
		t.Errorf("%d entries with the agent gone, want none", len(m.Entries))
	}
	noChatFor(t, client, 2500*time.Millisecond)
}

// A pane running no agent has no conversation to read.
func TestChatNotAnAgent(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	h := newFakeHost()
	h.fg = map[string]string{"k1": "zsh"}
	h.pids = map[string]int{"k1": 4242}
	r, client := startAuthed(t, h)
	r.chatDirs.Claude = f.home

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	m := readChat(t, client)
	if m.Error == "" {
		t.Error("no error on a pane without an agent, want one")
	}
	if len(m.Entries) != 0 {
		t.Errorf("%d entries, want none", len(m.Entries))
	}
	noChatFor(t, client, 2500*time.Millisecond)
}

// A conversation too large for one frame loses its oldest messages, never
// its newest.
func TestChatPayloadCap(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("x", 60<<10)
	in := ChatMsg{Pane: "k1", Entries: make([]agentchat.Entry, 40)}
	for i := range in.Entries {
		in.Entries[i] = agentchat.Entry{ID: string(rune('a' + i)), Role: "assistant", Text: text}
	}
	last := in.Entries[len(in.Entries)-1]

	out := fitChat(in)
	if n := len(chatJSON(out)); n > maxPayloadSize-1024 {
		t.Errorf("%d bytes of JSON, want at most %d", n, maxPayloadSize-1024)
	}
	if len(out.Entries) == 0 || out.Entries[len(out.Entries)-1] != last {
		t.Errorf("the last entry %+v is gone, want %+v kept", out.Entries, last)
	}
	if len(out.Entries) == len(in.Entries) {
		t.Errorf("%d entries kept, want some dropped", len(out.Entries))
	}
}

// Claude Code started again in the same pane is a new process with its own
// session file: the reader moves to it.
func TestChatAgentRestarted(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	r, client := startChatConn(t, f)

	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	readChat(t, client)

	f.write("sessions/4343.json", []byte(`{"pid":4343,"sessionId":"S3","cwd":"/x"}`))
	f.write("projects/-x/S3.jsonl", []byte(userLine("r1", "restarted")))
	h := r.host.(*fakeHost)
	h.mu.Lock()
	h.pids["k1"] = 4343
	h.mu.Unlock()

	m := readChat(t, client)
	if len(m.Entries) != 1 || m.Entries[0].ID != "r1" || m.Error != "" {
		t.Fatalf("after the restart: %+v", m)
	}
}

// The usage goes with the chat, and a change of it alone is sent too.
func TestChatUsage(t *testing.T) {
	f := newChatFixture(t)
	_, client := startChatConn(t, f)
	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	if m := readChat(t, client); m.Usage != nil || !m.UsageSetup {
		t.Fatalf("without the status line: %+v", m)
	}
	data := []byte(`{"session_id":"S1","context_window":{"context_window_size":200000,"used_percentage":25},"rate_limits":{"five_hour":{"used_percentage":12,"resets_at":4000000000}}}`)
	if err := agentchat.SaveClaudeUsage(f.home, data, time.Now()); err != nil {
		t.Fatal(err)
	}
	m := readChat(t, client)
	if m.UsageSetup || m.Usage == nil || *m.Usage.ContextLeft != 75 || m.Usage.Windows[0].Used != 12 || len(m.Entries) == 0 {
		t.Fatalf("with it: %+v", m)
	}
	noChatFor(t, client, 1500*time.Millisecond)
}
