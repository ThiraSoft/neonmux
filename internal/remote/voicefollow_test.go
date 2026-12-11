package remote

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeChat is a ChatSource whose entries the test sets.
type fakeChat struct {
	mu   sync.Mutex
	list []ChatEntry
}

func (c *fakeChat) Entries() ([]ChatEntry, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.list), true, nil
}

func (c *fakeChat) add(id, role, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, ChatEntry{ID: id, Role: role, Text: text})
}

// fakeVoiceHost has the panes and the agents of the test.
type fakeVoiceHost struct {
	mu       sync.Mutex
	sessions []SessionInfo
}

func (h *fakeVoiceHost) Sessions() []SessionInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := slices.Clone(h.sessions)
	for i := range out {
		if out[i].Agent != nil {
			a := *out[i].Agent
			out[i].Agent = &a
		}
	}
	return out
}
func (h *fakeVoiceHost) Foreground(string) string { return "claude" }
func (h *fakeVoiceHost) ForegroundPid(string) int { return 42 }

// agent sets the agent state of pane key.
func (h *fakeVoiceHost) agent(key, state, kind string, since time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.sessions {
		if h.sessions[i].Key == key {
			h.sessions[i].Agent = &AgentInfo{State: state, Kind: kind, Since: since}
			return
		}
	}
	h.sessions = append(h.sessions, SessionInfo{Key: key, Name: key, Agent: &AgentInfo{State: state, Kind: kind, Since: since}})
}

// fakeSpeech says "pcm:"+text, unless the test makes it fail or wait.
type fakeSpeech struct {
	mu    sync.Mutex
	fails int           // the next calls that fail
	hold  chan struct{} // when set, the next call waits for it to close
	asked []string
}

func (s *fakeSpeech) Speak(ctx context.Context, text string, chunk func([]byte, int) error) (int, error) {
	s.mu.Lock()
	s.asked = append(s.asked, text)
	hold := s.hold
	s.hold = nil
	fail := s.fails > 0
	if fail {
		s.fails--
	}
	s.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if fail {
		return 0, errVoiceDown
	}
	return 24000, chunk([]byte("pcm:"+text), 24000)
}

func (s *fakeSpeech) Transcribe(context.Context, []byte) (string, error) { return "", nil }

// fakeOut records what the phone gets.
type fakeOut struct {
	mu     sync.Mutex
	said   []string // the text of every sentence played to its end
	cur    []byte
	stops  int
	stopAt []uint32 // the seq each stop named
	states []string
	ch     chan struct{}
}

func newFakeOut() *fakeOut { return &fakeOut{ch: make(chan struct{}, 100)} }

func (o *fakeOut) audio(m AudioMsg) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cur = append(o.cur, m.Data...)
	if m.End {
		o.said = append(o.said, strings.TrimPrefix(string(o.cur), "pcm:"))
		o.cur = nil
		o.ch <- struct{}{}
	}
	return nil
}

func (o *fakeOut) stop(m VoiceStopMsg) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.stops++
	o.stopAt = append(o.stopAt, m.Seq)
	o.cur = nil
	return nil
}

func (o *fakeOut) status(m VoiceStatusMsg) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.states = append(o.states, m.Kind)
	return nil
}

// wait returns the sentences said once n of them are, or fails.
func (o *fakeOut) wait(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		o.mu.Lock()
		if len(o.said) >= n {
			out := slices.Clone(o.said)
			o.mu.Unlock()
			return out
		}
		o.mu.Unlock()
		select {
		case <-o.ch:
		case <-deadline:
			o.mu.Lock()
			defer o.mu.Unlock()
			t.Fatalf("%d sentences said, want %d: %q", len(o.said), n, o.said)
			return nil
		}
	}
}

// quiet checks that nothing more than n sentences gets said.
func (o *fakeOut) quiet(t *testing.T, n int) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.said) != n {
		t.Fatalf("said %q, want %d sentences", o.said, n)
	}
}

type followRig struct {
	clock *fakeClock
	reg   *voiceRegistry
	host  *fakeVoiceHost
	chat  *fakeChat
	svc   *fakeSpeech
	out   *fakeOut
	f     *voiceFollower
}

// newFollowRig follows pane "p" for device "d1", attached to a fake phone,
// with the given entries already in the transcript.
func newFollowRig(t *testing.T, entries ...ChatEntry) *followRig {
	t.Helper()
	g := &followRig{
		clock: newFakeClock(),
		host:  &fakeVoiceHost{sessions: []SessionInfo{{Key: "p", Name: "neonmux"}}},
		chat:  &fakeChat{list: entries},
		svc:   &fakeSpeech{},
		out:   newFakeOut(),
	}
	g.reg = newVoiceRegistry(g.clock.now)
	g.reg.set("d1", "p", true)
	g.f = newVoiceFollower(voiceFollowerDeps{
		reg:    g.reg,
		host:   g.host,
		source: func(string, int) ChatSource { return g.chat },
		svc:    g.svc,
		now:    g.clock.now,
	}, "d1", "p")
	t.Cleanup(g.f.close)
	g.f.attach(g.out)
	g.f.poll()
	return g
}

func TestFollowSkipsHistory(t *testing.T) {
	g := newFollowRig(t,
		ChatEntry{ID: "u0", Role: "user", Text: "Salut."},
		ChatEntry{ID: "a0", Role: "assistant", Text: "Vieux."},
		ChatEntry{ID: "a1", Role: "assistant", Text: "Vieux aussi."})
	g.f.poll()
	g.out.quiet(t, 0)
	g.chat.add("a2", "assistant", "Neuf. Encore.")
	g.f.poll()
	if got := g.out.wait(t, 2); !slices.Equal(got, []string{"Neuf.", "Encore."}) {
		t.Fatalf("said %q", got)
	}
	g.f.poll()
	g.out.quiet(t, 2)
}

func TestFollowFullTurn(t *testing.T) {
	g := newFollowRig(t)
	g.reg.arm("p")
	g.chat.add("u1", "user", "Question ?")
	g.chat.add("a1", "assistant", "Dit.\n<!-- details -->\nÉcrit.\n<!-- /details -->\nRedit.")
	g.f.poll()
	if got := g.out.wait(t, 2); !slices.Equal(got, []string{"Dit.", "Redit."}) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowFallbackTurn(t *testing.T) {
	g := newFollowRig(t)
	g.chat.add("u1", "user", "Question ?")
	g.chat.add("a1", "assistant", "Dit.\n## T\nÉcrit.")
	g.f.poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Dit."}) {
		t.Fatalf("said %q", got)
	}
	g.out.quiet(t, 1)
}

// A turn keeps its rule for every assistant entry until the next user entry.
func TestFollowTurnLasts(t *testing.T) {
	g := newFollowRig(t)
	g.reg.arm("p")
	g.chat.add("u1", "user", "Q")
	g.chat.add("a1", "assistant", "Un.")
	g.f.poll()
	g.out.wait(t, 1)
	g.chat.add("a2", "assistant", "Deux.\n## T\nTrois.")
	g.f.poll()
	if got := g.out.wait(t, 4); !slices.Equal(got, []string{"Un.", "Deux.", "T", "Trois."}) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowAnnounce(t *testing.T) {
	g := newFollowRig(t)
	t0 := g.clock.now()
	g.host.agent("golem", "working", "", t0)
	g.f.poll()
	g.host.agent("golem", "blocked", "permission", t0)
	g.f.poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"golem attend une permission"}) {
		t.Fatalf("said %q", got)
	}
	g.host.agent("p", "done", "", t0) // the followed pane: its own words say it
	g.f.poll()
	g.out.quiet(t, 1)
	g.host.agent("golem", "done", "", t0)
	g.f.poll()
	g.host.agent("golem", "error", "", t0)
	g.f.poll()
	g.host.agent("golem", "blocked", "question", t0.Add(time.Second))
	g.f.poll()
	want := []string{"golem attend une permission", "golem a fini", "golem a échoué", "golem a une question"}
	if got := g.out.wait(t, 4); !slices.Equal(got, want) {
		t.Fatalf("said %q", got)
	}
}

// What was already waiting when the car mode started is not news.
func TestFollowAnnounceSkipsStart(t *testing.T) {
	clock := newFakeClock()
	host := &fakeVoiceHost{sessions: []SessionInfo{{Key: "golem", Name: "golem", Agent: &AgentInfo{State: "blocked", Kind: "permission", Since: clock.now()}}}}
	reg := newVoiceRegistry(clock.now)
	out := newFakeOut()
	f := newVoiceFollower(voiceFollowerDeps{reg: reg, host: host, source: func(string, int) ChatSource { return &fakeChat{} }, svc: &fakeSpeech{}, now: clock.now}, "d1", "p")
	defer f.close()
	f.attach(out)
	f.poll()
	f.poll()
	out.quiet(t, 0)
}

func TestAnnouncePhrases(t *testing.T) {
	cases := map[string]string{
		"permission": "x attend une permission",
		"question":   "x a une question",
		"auth":       "x attend une connexion",
		"":           "x attend",
	}
	for kind, want := range cases {
		if got := announcement(AgentInfo{State: "working"}, AgentInfo{State: "blocked", Kind: kind}, "x"); got != want {
			t.Errorf("kind %q: %q, want %q", kind, got, want)
		}
	}
	if got := announcement(AgentInfo{State: "done"}, AgentInfo{State: "done"}, "x"); got != "" {
		t.Errorf("done twice: %q", got)
	}
	if got := gapSentence([]string{"a"}); got != "Pendant la coupure, a." {
		t.Errorf("one: %q", got)
	}
	if got := gapSentence([]string{"a", "b", "c"}); got != "Pendant la coupure, a, b et c." {
		t.Errorf("three: %q", got)
	}
}

func TestFollowAnnounceBetweenSentences(t *testing.T) {
	g := newFollowRig(t)
	t0 := g.clock.now()
	g.host.agent("golem", "working", "", t0)
	g.f.poll()
	hold := make(chan struct{})
	g.svc.mu.Lock()
	g.svc.hold = hold
	g.svc.mu.Unlock()
	g.chat.add("a1", "assistant", "Phrase un. Phrase deux.")
	g.f.poll()
	// The first sentence is being spoken: an agent finishes meanwhile.
	waitAsked(t, g.svc, 1)
	g.host.agent("golem", "done", "", t0)
	g.f.poll()
	close(hold)
	want := []string{"Phrase un.", "golem a fini", "Phrase deux."}
	if got := g.out.wait(t, 3); !slices.Equal(got, want) {
		t.Fatalf("said %q", got)
	}
}

// waitAsked waits for n requests to the voice service.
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

func TestFollowGap(t *testing.T) {
	g := newFollowRig(t)
	t0 := g.clock.now()
	g.host.agent("golem", "working", "", t0)
	g.host.agent("neonmux2", "working", "", t0)
	g.f.poll()
	g.f.detach()
	g.chat.add("a1", "assistant", "A. B.")
	g.host.agent("golem", "done", "", t0)
	g.f.poll()
	g.host.agent("neonmux2", "blocked", "permission", t0)
	g.f.poll()
	g.out.quiet(t, 0)
	g.clock.add(4 * time.Minute)
	g.f.poll()
	out := newFakeOut()
	g.f.attach(out)
	want := []string{"Pendant la coupure, golem a fini et neonmux2 attend une permission.", "A.", "B."}
	if got := out.wait(t, 3); !slices.Equal(got, want) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowGapExpires(t *testing.T) {
	g := newFollowRig(t)
	closed := make(chan struct{})
	g.f.deps.onClose = func() { close(closed) }
	g.f.detach()
	g.clock.add(4 * time.Minute)
	g.f.poll()
	if !g.reg.active("p") {
		t.Fatal("dropped within the grace")
	}
	g.clock.add(61 * time.Second)
	g.f.poll()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("follower not closed")
	}
	if g.reg.active("p") {
		t.Fatal("flag still on after the grace")
	}
}

func TestFollowVoiceDown(t *testing.T) {
	g := newFollowRig(t)
	g.svc.mu.Lock()
	g.svc.fails = 2
	g.svc.mu.Unlock()
	g.chat.add("a1", "assistant", "Un. Deux. Trois.")
	g.f.poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Trois."}) {
		t.Fatalf("said %q", got)
	}
	g.out.mu.Lock()
	defer g.out.mu.Unlock()
	if !slices.Equal(g.out.states, []string{"down"}) {
		t.Fatalf("status %q", g.out.states)
	}
}

func TestFollowHush(t *testing.T) {
	g := newFollowRig(t)
	hold := make(chan struct{})
	g.svc.mu.Lock()
	g.svc.hold = hold
	g.svc.mu.Unlock()
	g.chat.add("a1", "assistant", "Un. Deux. Trois.")
	g.f.poll()
	waitAsked(t, g.svc, 1)
	g.f.hush()
	close(hold)
	g.out.quiet(t, 0)
	g.out.mu.Lock()
	stops, at := g.out.stops, g.out.stopAt
	g.out.mu.Unlock()
	if stops != 1 || at[0] != 1 {
		t.Fatalf("%d stops, naming %v; want 1 naming sentence 1", stops, at)
	}
	// The rest of that answer is not wanted: silence until the user's next
	// message, whose answer is said.
	g.chat.add("a2", "assistant", "Suite.")
	g.f.poll()
	g.out.quiet(t, 0)
	g.chat.add("u2", "user", "Autre chose ?")
	g.chat.add("a3", "assistant", "Après.")
	g.f.poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Après."}) {
		t.Fatalf("said %q", got)
	}
}

// The hush holds over several polls of the same answer.
func TestFollowHushHolds(t *testing.T) {
	g := newFollowRig(t)
	g.f.hush()
	g.chat.add("a1", "assistant", "Suite.")
	g.f.poll()
	g.chat.add("a2", "assistant", "Encore la suite.")
	g.f.poll()
	g.out.quiet(t, 0)
}

func TestFollowSkip(t *testing.T) {
	g := newFollowRig(t)
	hold := make(chan struct{})
	defer close(hold)
	g.svc.mu.Lock()
	g.svc.hold = hold
	g.svc.mu.Unlock()
	g.chat.add("a1", "assistant", "Long. Suite.")
	g.f.poll()
	waitAsked(t, g.svc, 1)
	g.f.skip()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Suite."}) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowCloseStops(t *testing.T) {
	g := newFollowRig(t)
	g.f.close()
	if g.reg.active("p") {
		t.Fatal("flag still on after close")
	}
	g.chat.add("a1", "assistant", "Rien.")
	g.f.poll()
	g.out.quiet(t, 0)
}

// The followed pane waiting on a menu is said too (its menu is never read
// out), but not its done or error: its own words say those.
func TestFollowAnnounceOwnBlocked(t *testing.T) {
	g := newFollowRig(t)
	t0 := g.clock.now()
	g.host.agent("p", "working", "", t0)
	g.f.poll()
	g.host.agent("p", "blocked", "permission", t0)
	g.f.poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"neonmux attend une permission"}) {
		t.Fatalf("said %q", got)
	}
	g.host.agent("p", "done", "", t0)
	g.f.poll()
	g.out.quiet(t, 1)
}
