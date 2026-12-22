package remote

import (
	"bytes"
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ThiraSoft/neonmux/internal/voice"
)

// fakeLive is recordSpeech's live transcription: each Write gives a partial
// with the number of bytes received so far.
type fakeLive struct {
	s       *recordSpeech
	partial func(string, time.Duration)
	mu      sync.Mutex
	got     []byte
}

func (l *fakeLive) Write(p []byte) {
	l.mu.Lock()
	l.got = append(l.got, p...)
	n := len(l.got)
	l.mu.Unlock()
	l.partial(strconv.Itoa(n), time.Duration(n)*time.Second)
}

func (l *fakeLive) Finish(context.Context) (string, error) {
	if l.s.liveErr != nil {
		return "", l.s.liveErr
	}
	return l.s.heard, nil
}

func (l *fakeLive) Abort() { l.s.aborts.Add(1) }

func (s *recordSpeech) TranscribeLive(_ context.Context, rate int, partial func(string, time.Duration)) voice.Live {
	if rate != liveRate {
		panic("live rate " + strconv.Itoa(rate))
	}
	return &fakeLive{s: s, partial: partial}
}

// readKind reads statuses until one that is not a partial.
func readKind(t *testing.T, c *testClient) VoiceStatusMsg {
	t.Helper()
	for {
		if m := readStatus(t, c); m.Kind != "partial" {
			return m
		}
	}
}

// eventually waits for cond, failing after a second.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal(what)
}

func TestLiveRecordPartials(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendAsync(c,
		RecordMsg{ID: 1, Seq: 0, Live: true},
		RecordMsg{ID: 1, Seq: 1, Data: []byte("ab")},
		RecordMsg{ID: 1, Seq: 2, Data: []byte("cd")},
		RecordMsg{ID: 1, Seq: 3, Data: []byte("ef"), Last: true})
	for _, want := range []string{"2", "4", "6"} {
		if m := readStatus(t, c); m.Kind != "partial" || m.Text != want || m.ID != 1 || strconv.Itoa(m.Silence) != want+"000" {
			t.Fatalf("status %+v, want partial %s", m, want)
		}
	}
	if m := readStatus(t, c); m.Kind != "heard" || m.Text != "bonjour" {
		t.Fatalf("status %+v", m)
	}
	select {
	case <-g.svc.calls:
		t.Fatal("the file route was called although the live one answered")
	case <-time.After(50 * time.Millisecond):
	}
	if in := g.input("k1"); in != "" {
		t.Fatalf("pane got %q before any confirmation", in)
	}
}

func TestLiveRecordFallsBack(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	g.svc.liveErr = voice.ErrDown
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendAsync(c,
		RecordMsg{ID: 1, Seq: 0, Live: true},
		RecordMsg{ID: 1, Seq: 1, Data: []byte("abcd")},
		RecordMsg{ID: 1, Seq: 2, Data: []byte("ef"), Last: true})
	if m := readKind(t, c); m.Kind != "heard" || m.Text != "bonjour" {
		t.Fatalf("status %+v", m)
	}
	g.svc.mu2.Lock()
	defer g.svc.mu2.Unlock()
	if len(g.svc.got) != 1 || !bytes.Equal(g.svc.got[0], voice.PCMWAV([]byte("abcdef"), liveRate)) {
		t.Fatalf("file route got %q", g.svc.got)
	}
}

func TestLiveRecordCancelAborts(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendAsync(c,
		RecordMsg{ID: 1, Seq: 0, Live: true},
		RecordMsg{ID: 1, Seq: 1, Data: []byte("ab")},
		RecordMsg{ID: 1, Cancel: true},
		RecordMsg{ID: 1, Seq: 2, Data: []byte("cd"), Last: true})
	readStatus(t, c) // the partial of "ab"
	eventually(t, "Cancel did not abort the live transcription", func() bool { return g.svc.aborts.Load() == 1 })
	select {
	case <-g.svc.calls:
		t.Fatal("a cancelled recording was transcribed")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestLiveRecordDisconnectAborts(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendAsync(c,
		RecordMsg{ID: 1, Seq: 0, Live: true},
		RecordMsg{ID: 1, Seq: 1, Data: []byte("ab")})
	readStatus(t, c)
	c.rw.Close()
	eventually(t, "a lost connection left the live transcription open", func() bool { return g.svc.aborts.Load() == 1 })
}

// A new recording while one is live drops the first.
func TestLiveRecordReplaced(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendAsync(c,
		RecordMsg{ID: 1, Seq: 0, Live: true},
		RecordMsg{ID: 1, Seq: 1, Data: []byte("ab")},
		RecordMsg{ID: 2, Seq: 0, Live: true})
	readStatus(t, c)
	eventually(t, "the first live transcription stayed open", func() bool { return g.svc.aborts.Load() == 1 })
}

func TestLiveRecordTooLong(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	msgs := []any{RecordMsg{ID: 1, Seq: 0, Live: true}}
	piece := 256 * 1024
	for seq, left := 1, maxLiveRecord+1; left > 0; seq++ {
		n := min(piece, left)
		left -= n
		msgs = append(msgs, RecordMsg{ID: 1, Seq: seq, Data: make([]byte, n), Last: left == 0})
	}
	sendAsync(c, msgs...)
	if m := readKind(t, c); m.Kind != "empty" {
		t.Fatalf("status %+v", m)
	}
	if g.svc.aborts.Load() != 1 {
		t.Fatalf("%d aborts, want 1", g.svc.aborts.Load())
	}
	select {
	case <-g.svc.calls:
		t.Fatal("a recording too long was transcribed")
	case <-time.After(100 * time.Millisecond):
	}
}

// Car mode loads the transcription model before the first words: one
// warm-up per car mode, not per connection.
func TestVoiceOnWarms(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	eventually(t, "no warm-up", func() bool { return g.svc.warm.Load() == 1 })
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	time.Sleep(100 * time.Millisecond)
	if n := g.svc.warm.Load(); n != 1 {
		t.Fatalf("%d warm-ups, want 1", n)
	}
}
