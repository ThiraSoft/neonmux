package remote

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThiraSoft/neonmux/vt"
)

func TestVoiceFramesRoundTrip(t *testing.T) {
	msgs := []struct {
		typ uint8
		msg any
		new func() any
	}{
		{wVoice, VoiceMsg{Pane: "k1", On: true, Skip: true}, func() any { return &VoiceMsg{} }},
		{wRecord, RecordMsg{ID: 7, Seq: 2, Data: []byte{1, 2, 3}, Last: true, Cancel: true}, func() any { return &RecordMsg{} }},
		{wAudio, AudioMsg{Seq: 3, Rate: 24000, Data: []byte{4, 5}, End: true}, func() any { return &AudioMsg{} }},
		{wVoiceStop, VoiceStopMsg{Seq: 4}, func() any { return &VoiceStopMsg{} }},
		{wVoiceStatus, VoiceStatusMsg{Kind: "heard", Text: "bonjour"}, func() any { return &VoiceStatusMsg{} }},
	}
	for _, m := range msgs {
		var buf bytes.Buffer
		if err := writeFrame(&buf, m.typ, m.msg); err != nil {
			t.Fatal(err)
		}
		typ, payload, err := readFrame(&buf)
		if err != nil || typ != m.typ {
			t.Fatalf("type %d: read %d, %v", m.typ, typ, err)
		}
		if m.new == nil {
			if len(payload) != 0 {
				t.Fatalf("type %d: payload %q", m.typ, payload)
			}
			continue
		}
		got := m.new()
		if err := json.Unmarshal(payload, got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reflect.ValueOf(got).Elem().Interface(), m.msg) {
			t.Fatalf("type %d: %+v, want %+v", m.typ, got, m.msg)
		}
	}
}

// fakeSpeech says "pcm:"+text, unless the test makes it wait.
type fakeSpeech struct {
	mu    sync.Mutex
	hold  chan struct{} // when set, the next call waits for it to close
	asked []string
}

func (s *fakeSpeech) Speak(ctx context.Context, text string, chunk func([]byte, int) error) (int, error) {
	s.mu.Lock()
	s.asked = append(s.asked, text)
	hold := s.hold
	s.hold = nil
	s.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return 24000, chunk([]byte("pcm:"+text), 24000)
}

// waitAsked waits for the voice service to be asked n sentences.
func waitAsked(t *testing.T, s *fakeSpeech, n int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		s.mu.Lock()
		k := len(s.asked)
		s.mu.Unlock()
		if k >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("voice service not asked %d times", n)
}

// recordSpeech is a voice service that says "pcm:"+text and hears heard.
type recordSpeech struct {
	fakeSpeech
	heard string
	mu2   sync.Mutex
	got   [][]byte
	calls chan struct{}

	liveErr error        // what Finish of a live transcription returns
	aborts  atomic.Int32 // live transcriptions aborted
	warm    atomic.Int32 // warm-ups of the model (not counted in got)
}

func (s *recordSpeech) Warm(context.Context) { s.warm.Add(1) }

func (s *recordSpeech) Transcribe(_ context.Context, wav []byte) (string, error) {
	s.mu2.Lock()
	s.got = append(s.got, wav)
	s.mu2.Unlock()
	s.calls <- struct{}{}
	return s.heard, nil
}

type voiceRig struct {
	r      *Remote
	h      *fakeHost
	f      *chatFixture
	svc    *recordSpeech
	origin string
	key    *ecdsa.PrivateKey
	cred   []byte
	signs  uint32
}

// newVoiceRig is a remote whose pane k1 runs Claude Code, with a phone
// device registered; connect opens a connection of that phone.
func newVoiceRig(t *testing.T) *voiceRig {
	t.Helper()
	f := newChatFixture(t)
	h := newFakeHost()
	h.fg = map[string]string{"k1": "claude"}
	h.pids = map[string]int{"k1": 4242}
	h.terms["k1"] = vt.New(20, 3, 100)
	h.sessions = []SessionInfo{{Key: "k1", Name: "k1"}}
	r, _ := setupTestRemote(t, h)
	r.chatDirs.Claude = f.home
	r.voice = newVoiceRegistry(time.Now)
	r.voiceEvery = 20 * time.Millisecond
	svc := &recordSpeech{heard: "bonjour", calls: make(chan struct{}, 10)}
	r.voiceSvc = svc
	key, pub := makeTestP256Key(t)
	g := &voiceRig{r: r, h: h, f: f, svc: svc, origin: "https://host.ts.net", key: key, cred: []byte("cred-voice")}
	if err := r.devices.Add(Device{ID: "dev-voice", Name: "phone", CredID: g.cred, PubKey: pub, Origin: g.origin}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.closeVoice)
	return g
}

// connect opens an authenticated connection of the phone.
func (g *voiceRig) connect(t *testing.T) *testClient {
	t.Helper()
	sRw, cRw := net.Pipe()
	client := &testClient{rw: cRw}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	t.Cleanup(func() { cRw.Close() })
	go g.r.serveConn(ctx, sRw, g.origin, netip.MustParseAddr("192.168.1.100"))
	typ, payload := client.readMsg(t)
	if typ != wChallenge {
		t.Fatalf("expected wChallenge, got %d", typ)
	}
	var ch ChallengeMsg
	_ = json.Unmarshal(payload, &ch)
	g.signs++
	cd := makeTestClientDataJSON(t, "webauthn.get", g.origin, ch.Nonce)
	ad := makeTestAuthData(t, g.origin, 0x01|0x04, g.signs)
	_, sessPub := makeTestP256Key(t)
	client.writeMsg(t, wAuth, AuthMsg{
		Assertion:  AssertionWire{CredID: g.cred, AuthData: ad, ClientData: cd, Sig: signAssertion(t, g.key, ad, cd)},
		SessionPub: sessPub,
	})
	readUntil(t, client, wAuthed, wError)
	return client
}

// readStatus reads the next VoiceStatus, skipping nohook.
func readStatus(t *testing.T, c *testClient) VoiceStatusMsg {
	t.Helper()
	for {
		var m VoiceStatusMsg
		if err := json.Unmarshal(readUntil(t, c, wVoiceStatus, wError), &m); err != nil {
			t.Fatal(err)
		}
		if m.Kind != "nohook" {
			return m
		}
	}
}

// sendWAV sends wav in pieces of size, as recording id. The pieces are
// written by another goroutine: the pipe is synchronous, and the daemon
// answers the first one (VoiceStop) while the others come.
func sendWAV(t *testing.T, c *testClient, id uint32, wav []byte, size int) {
	t.Helper()
	var msgs []any
	for seq := 0; len(wav) > 0; seq++ {
		n := min(size, len(wav))
		msgs = append(msgs, RecordMsg{ID: id, Seq: seq, Data: wav[:n], Last: n == len(wav)})
		wav = wav[n:]
	}
	sendAsync(c, msgs...)
}

// sendAsync writes Record messages from another goroutine, in order.
func sendAsync(c *testClient, msgs ...any) {
	go func() {
		for _, m := range msgs {
			if writeFrame(c.rw, wRecord, m) != nil {
				return
			}
		}
	}()
}

func (g *voiceRig) input(key string) string {
	g.h.mu.Lock()
	defer g.h.mu.Unlock()
	return string(g.h.inputs[key])
}

func TestVoiceOnSaysNoHook(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	var m VoiceStatusMsg
	json.Unmarshal(readUntil(t, c, wVoiceStatus, wError), &m)
	if m.Kind != "nohook" {
		t.Fatalf("status %+v, want nohook", m)
	}
	if !g.r.voice.active("k1") {
		t.Fatal("voice flag not set")
	}
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: false})
	deadline := time.Now().Add(2 * time.Second)
	for g.r.voice.active("k1") {
		if time.Now().After(deadline) {
			t.Fatal("voice flag still set after off")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRecordAssembles(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	wav := bytes.Repeat([]byte("0123456789"), 30)
	sendWAV(t, c, 1, wav, 100)
	m := readStatus(t, c)
	if m.Kind != "heard" || m.Text != "bonjour" {
		t.Fatalf("status %+v", m)
	}
	g.svc.mu2.Lock()
	got := g.svc.got
	g.svc.mu2.Unlock()
	if len(got) != 1 || !bytes.Equal(got[0], wav) {
		t.Fatalf("transcribed %d recordings", len(got))
	}
	// Nothing is typed: the phone shows the text and sends it once the
	// user confirms.
	time.Sleep(100 * time.Millisecond)
	if in := g.input("k1"); in != "" {
		t.Fatalf("pane got %q before any confirmation", in)
	}
}

func TestRecordEmpty(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	g.svc.heard = "  "
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendWAV(t, c, 1, []byte("RIFFxxxx"), 100)
	if m := readStatus(t, c); m.Kind != "empty" {
		t.Fatalf("status %+v", m)
	}
	time.Sleep(200 * time.Millisecond)
	if in := g.input("k1"); in != "" {
		t.Fatalf("pane got %q", in)
	}
}

func TestRecordTooLong(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendWAV(t, c, 1, make([]byte, maxRecord+1), 256*1024)
	if m := readStatus(t, c); m.Kind != "empty" {
		t.Fatalf("status %+v", m)
	}
	select {
	case <-g.svc.calls:
		t.Fatal("a recording too long was transcribed")
	case <-time.After(100 * time.Millisecond):
	}
	if in := g.input("k1"); in != "" {
		t.Fatalf("pane got %q", in)
	}
}

func TestRecordCancel(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendAsync(c,
		RecordMsg{ID: 1, Seq: 0, Data: []byte("abc")},
		RecordMsg{ID: 1, Cancel: true},
		RecordMsg{ID: 1, Seq: 1, Data: []byte("def"), Last: true},
		RecordMsg{ID: 2, Seq: 0, Data: []byte("second"), Last: true})
	readStatus(t, c)
	g.svc.mu2.Lock()
	defer g.svc.mu2.Unlock()
	if len(g.svc.got) != 1 || string(g.svc.got[0]) != "second" {
		t.Fatalf("transcribed %q", g.svc.got)
	}
}

func TestRecordFlushes(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	c.writeMsg(t, wRecord, RecordMsg{ID: 1, Seq: 0, Data: []byte("abc")})
	readUntil(t, c, wVoiceStop, wError)
}

// readSaid reads audio until n sentences ended, and returns their text.
func readSaid(t *testing.T, c *testClient, n int) []string {
	t.Helper()
	var said []string
	var cur []byte
	for len(said) < n {
		var m AudioMsg
		if err := json.Unmarshal(readUntil(t, c, wAudio, wError), &m); err != nil {
			t.Fatal(err)
		}
		cur = append(cur, m.Data...)
		if m.End {
			said = append(said, strings.TrimPrefix(string(cur), "pcm:"))
			cur = nil
		}
	}
	return said
}

func TestVoiceSpeaksNewMessages(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	readUntil(t, c, wVoiceStatus, wError) // nohook: the follower started
	g.f.append("S1", assistantLine("v1", "Nouveau message."))
	if got := readSaid(t, c, 1); got[0] != "Nouveau message." {
		t.Fatalf("said %q", got)
	}
}

func TestVoiceSurvivesReconnect(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	readUntil(t, c, wVoiceStatus, wError)
	c.rw.Close()
	// The follower notes the phone left before the message comes.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if g.r.follower("dev-voice") == nil {
			t.Fatal("follower gone")
		}
		g.r.voice.mu.Lock()
		d := g.r.voice.devices["dev-voice"]
		away := d != nil && !d.lostAt.IsZero()
		g.r.voice.mu.Unlock()
		if away {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("follower still attached")
		}
		time.Sleep(5 * time.Millisecond)
	}
	g.f.append("S1", assistantLine("v2", "Pendant que tu roulais."))
	time.Sleep(100 * time.Millisecond)
	if !g.r.voice.active("k1") {
		t.Fatal("flag dropped at once")
	}
	c2 := g.connect(t)
	c2.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	if got := readSaid(t, c2, 1); got[0] != "Pendant que tu roulais." {
		t.Fatalf("said %q", got)
	}
}

func TestVoiceSkip(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	hold := make(chan struct{})
	defer close(hold)
	g.svc.hold = hold
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	readUntil(t, c, wVoiceStatus, wError)
	g.f.append("S1", assistantLine("v3", "Longue. Suivante."))
	waitAsked(t, &g.svc.fakeSpeech, 1)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true, Skip: true})
	if got := readSaid(t, c, 1); got[0] != "Suivante." {
		t.Fatalf("said %q", got)
	}
}

// What is said while the pane's agent waits on a menu is not typed: an
// enter there could answer the menu.
func TestRecordRefusedWhileBlocked(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	g.h.mu.Lock()
	g.h.sessions = []SessionInfo{{Key: "k1", Name: "k1", Agent: &AgentInfo{State: "blocked", Kind: "permission"}}}
	g.h.mu.Unlock()
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	sendWAV(t, c, 1, []byte("RIFFxxxx"), 100)
	if m := readStatus(t, c); m.Kind != "blocked" {
		t.Fatalf("status %+v", m)
	}
	time.Sleep(100 * time.Millisecond)
	if in := g.input("k1"); in != "" {
		t.Fatalf("pane got %q", in)
	}
}

// The phone's stop button stops the answer being said.
func TestVoiceStop(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	c := g.connect(t)
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", On: true})
	c.writeMsg(t, wVoice, VoiceMsg{Pane: "k1", Stop: true})
	// The follower hushed: it is what sends the stop.
	readUntil(t, c, wVoiceStop, wError)
}

// choiceSpeech is a voice service with three voices.
type choiceSpeech struct {
	*recordSpeech
	label, stt atomic.Value
}

func (s *choiceSpeech) Transcriptions() []string           { return []string{"CPU", "GPU"} }
func (s *choiceSpeech) Transcription() string              { return s.stt.Load().(string) }
func (s *choiceSpeech) ChooseTranscription(l string) error { s.stt.Store(l); return nil }

func (s *choiceSpeech) Labels() []string      { return []string{"HD", "CPU", "Nix"} }
func (s *choiceSpeech) Label() string         { return s.label.Load().(string) }
func (s *choiceSpeech) Choose(l string) error { s.label.Store(l); return nil }

// The phone switches the machine's voice and is told the one in use; with a
// single voice, it is told of none.
func TestVoicePick(t *testing.T) {
	t.Parallel()
	g := newVoiceRig(t)
	if m := g.r.authedMsg("d", "r", time.Now()); m.Voice != nil {
		t.Fatalf("one voice, yet Authed says %+v", m.Voice)
	}
	svc := &choiceSpeech{recordSpeech: g.svc}
	svc.label.Store("HD")
	svc.stt.Store("CPU")
	g.r.voiceSvc = svc
	c := g.connect(t)
	for _, tc := range []struct {
		ask  VoicePickMsg
		want string
	}{
		{VoicePickMsg{Label: "Nix"}, "Nix"},
		{VoicePickMsg{Light: true}, "CPU"}, // an app older than the labels
		{VoicePickMsg{}, "HD"},
	} {
		c.writeMsg(t, wVoicePick, tc.ask)
		var m VoicePickMsg
		json.Unmarshal(readUntil(t, c, wVoicePick, wError), &m)
		if m.Label != tc.want || svc.Label() != tc.want || m.Light != (tc.want != "HD") || len(m.Labels) != 3 {
			t.Fatalf("asked %+v, answered %+v", tc.ask, m)
		}
	}
	// The transcription changes alone.
	c.writeMsg(t, wVoicePick, VoicePickMsg{STT: "GPU"})
	var m VoicePickMsg
	json.Unmarshal(readUntil(t, c, wVoicePick, wError), &m)
	if m.STT != "GPU" || m.Label != "HD" || len(m.STTs) != 2 {
		t.Fatalf("answered %+v", m)
	}
	if a := g.r.authedMsg("d", "r", time.Now()); a.Voice == nil || a.Voice.Label != "HD" {
		t.Fatalf("Authed says %+v", a.Voice)
	}
}
