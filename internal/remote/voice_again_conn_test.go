package remote

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/ThiraSoft/neonmux/internal/voice"
)

// A recording kept by the phone without network comes whole: transcribed as
// one, without partials nor silencing the speech, and answered with its id.
func TestRecordAgain(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendAsync(c,
		RecordMsg{ID: 9, Seq: 0, Live: true, Again: true},
		RecordMsg{ID: 9, Seq: 1, Data: []byte("abcd")},
		RecordMsg{ID: 9, Seq: 2, Data: []byte("ef"), Last: true})
	for {
		typ, payload := c.readMsg(t)
		if typ == wVoiceStop {
			t.Fatal("the speech was silenced")
		}
		if typ != wVoiceStatus {
			continue
		}
		var m VoiceStatusMsg
		if err := json.Unmarshal(payload, &m); err != nil {
			t.Fatal(err)
		}
		if m.Kind == "nohook" {
			continue
		}
		if m.Kind != "heard" || m.ID != 9 || m.Text != "bonjour" {
			t.Fatalf("status %+v", m)
		}
		break
	}
	g.svc.mu2.Lock()
	defer g.svc.mu2.Unlock()
	if len(g.svc.got) != 1 || !bytes.Equal(g.svc.got[0], voice.PCMWAV([]byte("abcdef"), liveRate)) {
		t.Fatalf("transcribed %d recordings", len(g.svc.got))
	}
}

// A text sent again on a new connection is acknowledged, not typed twice.
func TestTextTypedOnce(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	for i := range 2 {
		c := g.connect(t)
		c.writeMsg(t, wWatch, WatchMsg{Key: "k1"})
		c.writeMsg(t, wText, TextMsg{Text: "salut", Enter: true, ID: "a"})
		if m := readStatus(t, c); m.Kind != "typed" || m.Ref != "a" {
			t.Fatalf("time %d: status %+v", i, m)
		}
		c.rw.Close()
	}
	if in := g.input("k1"); in != "salut\r" {
		t.Fatalf("pane got %q", in)
	}
}

// The agent may be in a menu when a kept message arrives: not typed.
func TestTextWithIDRefusedWhileBlocked(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	g.h.sessions = []SessionInfo{{Key: "k1", Name: "k1", Agent: &AgentInfo{State: "blocked", Kind: "permission"}}}
	c := g.connect(t)
	c.writeMsg(t, wWatch, WatchMsg{Key: "k1"})
	c.writeMsg(t, wText, TextMsg{Text: "salut", Enter: true, ID: "a"})
	if m := readStatus(t, c); m.Kind != "blocked" || m.Ref != "a" {
		t.Fatalf("status %+v", m)
	}
	if in := g.input("k1"); in != "" {
		t.Fatalf("pane got %q", in)
	}
}

func TestTypedTextsForgets(t *testing.T) {
	t.Parallel()
	var tt typedTexts
	now := time.Now()
	if !tt.first("d", "a", now) || tt.first("d", "a", now) || !tt.first("e", "a", now) || !tt.has("d", "a") {
		t.Fatal("wrong first")
	}
	if !tt.first("d", "a", now.Add(typedKeep)) {
		t.Fatal("remembered forever")
	}
}

// record sends a live recording named ref, up to pieces, without its end, and
// waits for the partial of each.
func (g *voiceRig) record(t *testing.T, c *testClient, ref string, pieces ...string) {
	t.Helper()
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	msgs := []any{RecordMsg{ID: 1, Seq: 0, Live: true, Ref: ref}}
	for i, p := range pieces {
		msgs = append(msgs, RecordMsg{ID: 1, Seq: i + 1, Data: []byte(p)})
	}
	sendAsync(c, msgs...)
	for range pieces {
		if m := readStatus(t, c); m.Kind != "partial" {
			t.Fatalf("status %+v, want partial", m)
		}
	}
}

func (g *voiceRig) ask(t *testing.T, ref string) VoiceStatusMsg {
	t.Helper()
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	c.writeMsg(t, wRecord, RecordMsg{ID: 7, Seq: 0, Ask: true, Ref: ref})
	m := readStatus(t, c)
	if m.ID != 7 {
		t.Fatalf("status %+v, want id 7", m)
	}
	return m
}

// The silence that ends the message was heard, but the phone was cut off
// before it knew: it gets the text, its connection closed or not.
func TestAskAfterHush(t *testing.T) {
	t.Parallel()
	for _, closed := range []bool{true, false} {
		g := newVoiceRig(t)
		c := g.connect(t)
		g.record(t, c, "a", "abcd") // fakeLive: 4 bytes, 4 s of silence
		if closed {
			c.rw.Close()
		}
		if m := g.ask(t, "a"); m.Kind != "heard" || m.Text != "4" {
			t.Fatalf("closed %v: status %+v", closed, m)
		}
	}
}

// Cut before that silence, or never heard of: the audio is needed.
func TestAskCutOrUnknown(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	g.record(t, c, "a", "ab")
	c.rw.Close()
	for _, ref := range []string{"a", "b"} {
		if m := g.ask(t, ref); m.Kind != "need" {
			t.Fatalf("%s: status %+v", ref, m)
		}
	}
}

// All of it had come: it is not transcribed again.
func TestAskAfterEnd(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	g.record(t, c, "a", "ab")
	c.writeMsg(t, wRecord, RecordMsg{ID: 1, Seq: 2, Last: true})
	c.rw.Close()
	if m := g.ask(t, "a"); m.Kind != "heard" || m.Text != "bonjour" {
		t.Fatalf("status %+v", m)
	}
	if len(g.svc.calls) != 0 {
		t.Fatal("transcribed again")
	}
}
