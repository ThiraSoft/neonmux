package voice

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
)

// fakeClock is a time the test moves by hand.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newFakeClock() *fakeClock           { return &fakeClock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)} }

// fakeChat is a agentchat.Source whose entries the test sets.
type fakeChat struct {
	mu   sync.Mutex
	list []agentchat.Entry
}

func (c *fakeChat) Entries() ([]agentchat.Entry, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.list), true, nil
}

func (c *fakeChat) add(id, role, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, agentchat.Entry{ID: id, Role: role, Text: text})
}

// fakeVoiceHost has the panes and the agents of the test.
type fakeVoiceHost struct {
	mu       sync.Mutex
	sessions []Pane
}

func (h *fakeVoiceHost) panes() []Pane {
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
			h.sessions[i].Agent = &Agent{State: state, Kind: kind, Since: since}
			return
		}
	}
	h.sessions = append(h.sessions, Pane{Key: key, Name: key, Agent: &Agent{State: state, Kind: kind, Since: since}})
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
		return 0, ErrDown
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

func (o *fakeOut) Audio(_ context.Context, m Audio) error {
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

func (o *fakeOut) Stop(seq uint32) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.stops++
	o.stopAt = append(o.stopAt, seq)
	o.cur = nil
	return nil
}

func (o *fakeOut) Down() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.states = append(o.states, "down")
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
	armed atomic.Bool // the next user message asks for a spoken answer
	host  *fakeVoiceHost
	chat  *fakeChat
	svc   *fakeSpeech
	out   *fakeOut
	f     *Follower
}

// newFollowRig follows pane "p" for device "d1", attached to a fake phone,
// with the given entries already in the transcript.
func newFollowRig(t *testing.T, entries ...agentchat.Entry) *followRig {
	t.Helper()
	g := &followRig{
		clock: newFakeClock(),
		host:  &fakeVoiceHost{sessions: []Pane{{Key: "p", Name: "neonmux"}}},
		chat:  &fakeChat{list: entries},
		svc:   &fakeSpeech{},
		out:   newFakeOut(),
	}
	g.f = NewFollower(Deps{
		Host:   g.host,
		Open:   func(string, int) agentchat.Source { return g.chat },
		Speech: g.svc,
		Panes:  g.host.panes,
		Turn:   func(string) bool { return g.armed.Swap(false) },
		Grace:  5 * time.Minute,
		Now:    g.clock.now,
	}, "p")
	t.Cleanup(g.f.Close)
	g.f.Attach(g.out)
	g.f.Poll()
	return g
}

func TestFollowSkipsHistory(t *testing.T) {
	g := newFollowRig(t,
		agentchat.Entry{ID: "u0", Role: "user", Text: "Salut."},
		agentchat.Entry{ID: "a0", Role: "assistant", Text: "Vieux."},
		agentchat.Entry{ID: "a1", Role: "assistant", Text: "Vieux aussi."})
	g.f.Poll()
	g.out.quiet(t, 0)
	g.chat.add("a2", "assistant", "Neuf. Encore.")
	g.f.Poll()
	if got := g.out.wait(t, 2); !slices.Equal(got, []string{"Neuf.", "Encore."}) {
		t.Fatalf("said %q", got)
	}
	g.f.Poll()
	g.out.quiet(t, 2)
}

func TestFollowFullTurn(t *testing.T) {
	g := newFollowRig(t)
	g.armed.Store(true)
	g.chat.add("u1", "user", "Question ?")
	g.chat.add("a1", "assistant", "Dit.\n<!-- details -->\nÉcrit.\n<!-- /details -->\nRedit.")
	g.f.Poll()
	if got := g.out.wait(t, 2); !slices.Equal(got, []string{"Dit.", "Redit."}) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowFallbackTurn(t *testing.T) {
	g := newFollowRig(t)
	g.chat.add("u1", "user", "Question ?")
	g.chat.add("a1", "assistant", "Dit.\n## T\nÉcrit.")
	g.f.Poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Dit."}) {
		t.Fatalf("said %q", got)
	}
	g.out.quiet(t, 1)
}

// A turn keeps its rule for every assistant entry until the next user entry.
func TestFollowTurnLasts(t *testing.T) {
	g := newFollowRig(t)
	g.armed.Store(true)
	g.chat.add("u1", "user", "Q")
	g.chat.add("a1", "assistant", "Un.")
	g.f.Poll()
	g.out.wait(t, 1)
	g.chat.add("a2", "assistant", "Deux.\n## T\nTrois.")
	g.f.Poll()
	if got := g.out.wait(t, 4); !slices.Equal(got, []string{"Un.", "Deux.", "T", "Trois."}) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowAnnounce(t *testing.T) {
	g := newFollowRig(t)
	t0 := g.clock.now()
	g.host.agent("golem", "working", "", t0)
	g.f.Poll()
	g.host.agent("golem", "blocked", "permission", t0)
	g.f.Poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"golem attend une permission"}) {
		t.Fatalf("said %q", got)
	}
	g.host.agent("p", "done", "", t0) // the followed pane: its own words say it
	g.f.Poll()
	g.out.quiet(t, 1)
	g.host.agent("golem", "done", "", t0)
	g.f.Poll()
	g.host.agent("golem", "error", "", t0)
	g.f.Poll()
	g.host.agent("golem", "blocked", "question", t0.Add(time.Second))
	g.f.Poll()
	want := []string{"golem attend une permission", "golem a fini", "golem a échoué", "golem a une question"}
	if got := g.out.wait(t, 4); !slices.Equal(got, want) {
		t.Fatalf("said %q", got)
	}
}

// Only the kinds asked for are said.
func TestFollowAnnounceKinds(t *testing.T) {
	for _, tc := range []struct {
		kinds, want []string
	}{
		{[]string{AnnounceWaiting, AnnounceError}, []string{"golem attend une permission", "golem a échoué"}},
		{[]string{AnnounceDone}, []string{"golem a fini"}},
		{[]string{}, nil},
	} {
		g := newFollowRig(t)
		g.f.deps.Announce = tc.kinds
		t0 := g.clock.now()
		for _, st := range [][2]string{{"working", ""}, {"blocked", "permission"}, {"done", ""}, {"error", ""}} {
			g.host.agent("golem", st[0], st[1], t0)
			g.f.Poll()
		}
		if len(tc.want) > 0 {
			if got := g.out.wait(t, len(tc.want)); !slices.Equal(got, tc.want) {
				t.Errorf("%q: said %q", tc.kinds, got)
			}
		}
		g.out.quiet(t, len(tc.want))
	}
}

// What was already waiting when the car mode started is not news.
func TestFollowAnnounceSkipsStart(t *testing.T) {
	clock := newFakeClock()
	host := &fakeVoiceHost{sessions: []Pane{{Key: "golem", Name: "golem", Agent: &Agent{State: "blocked", Kind: "permission", Since: clock.now()}}}}
	out := newFakeOut()
	f := NewFollower(Deps{Host: host, Panes: host.panes, Open: func(string, int) agentchat.Source { return &fakeChat{} }, Speech: &fakeSpeech{}, Now: clock.now}, "p")
	defer f.Close()
	f.Attach(out)
	f.Poll()
	f.Poll()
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
		if got := announcement(Agent{State: "working"}, Agent{State: "blocked", Kind: kind}, "x"); got != want {
			t.Errorf("kind %q: %q, want %q", kind, got, want)
		}
	}
	if got := announcement(Agent{State: "done"}, Agent{State: "done"}, "x"); got != "" {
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
	g.f.Poll()
	hold := make(chan struct{})
	g.svc.mu.Lock()
	g.svc.hold = hold
	g.svc.mu.Unlock()
	g.chat.add("a1", "assistant", "Phrase un. Phrase deux.")
	g.f.Poll()
	// The first sentence is being spoken: an agent finishes meanwhile.
	waitAsked(t, g.svc, 1)
	g.host.agent("golem", "done", "", t0)
	g.f.Poll()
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
	g.f.Poll()
	g.f.Detach(g.out)
	g.chat.add("a1", "assistant", "A. B.")
	g.host.agent("golem", "done", "", t0)
	g.f.Poll()
	g.host.agent("neonmux2", "blocked", "permission", t0)
	g.f.Poll()
	g.out.quiet(t, 0)
	g.clock.add(4 * time.Minute)
	g.f.Poll()
	out := newFakeOut()
	g.f.Attach(out)
	want := []string{"Pendant la coupure, golem a fini et neonmux2 attend une permission.", "A.", "B."}
	if got := out.wait(t, 3); !slices.Equal(got, want) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowGapExpires(t *testing.T) {
	g := newFollowRig(t)
	closed := make(chan struct{})
	g.f.deps.OnClose = func() { close(closed) }
	g.f.Detach(g.out)
	g.clock.add(4 * time.Minute)
	g.f.Poll()
	select {
	case <-closed:
		t.Fatal("closed within the grace")
	default:
	}
	g.clock.add(61 * time.Second)
	g.f.Poll()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("follower not closed")
	}
}

func TestFollowVoiceDown(t *testing.T) {
	g := newFollowRig(t)
	g.svc.mu.Lock()
	g.svc.fails = 2
	g.svc.mu.Unlock()
	g.chat.add("a1", "assistant", "Un. Deux. Trois.")
	g.f.Poll()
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
	g.f.Poll()
	waitAsked(t, g.svc, 1)
	g.f.Hush()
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
	g.f.Poll()
	g.out.quiet(t, 0)
	g.chat.add("u2", "user", "Autre chose ?")
	g.chat.add("a3", "assistant", "Après.")
	g.f.Poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Après."}) {
		t.Fatalf("said %q", got)
	}
}

// The hush holds over several polls of the same answer.
func TestFollowHushHolds(t *testing.T) {
	g := newFollowRig(t)
	g.f.Hush()
	g.chat.add("a1", "assistant", "Suite.")
	g.f.Poll()
	g.chat.add("a2", "assistant", "Encore la suite.")
	g.f.Poll()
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
	g.f.Poll()
	waitAsked(t, g.svc, 1)
	g.f.Skip()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Suite."}) {
		t.Fatalf("said %q", got)
	}
}

func TestFollowCloseStops(t *testing.T) {
	g := newFollowRig(t)
	g.f.Close()
	g.chat.add("a1", "assistant", "Rien.")
	g.f.Poll()
	g.out.quiet(t, 0)
}

// The followed pane waiting on a menu is said too (its menu is never read
// out), but not its done or error: its own words say those.
func TestFollowAnnounceOwnBlocked(t *testing.T) {
	g := newFollowRig(t)
	t0 := g.clock.now()
	g.host.agent("p", "working", "", t0)
	g.f.Poll()
	g.host.agent("p", "blocked", "permission", t0)
	g.f.Poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"neonmux attend une permission"}) {
		t.Fatalf("said %q", got)
	}
	g.host.agent("p", "done", "", t0)
	g.f.Poll()
	g.out.quiet(t, 1)
}

// Muted, nothing is queued and what was queued is dropped; unmuted, the
// follower goes on with the next message only.
func TestFollowMuted(t *testing.T) {
	g := newFollowRig(t)
	g.f.SetMuted(true)
	g.chat.add("a1", "assistant", "Tu.")
	g.f.Poll()
	g.out.quiet(t, 0)
	g.f.SetMuted(false)
	g.f.Poll()
	g.out.quiet(t, 0)
	g.chat.add("a2", "assistant", "Dit.")
	g.f.Poll()
	if got := g.out.wait(t, 1); !slices.Equal(got, []string{"Dit."}) {
		t.Fatalf("said %q", got)
	}
}

// Without Turn, every answer is read whole; without Panes, no agent is
// announced.
func TestFollowDesktopDeps(t *testing.T) {
	host := &fakeVoiceHost{}
	chat := &fakeChat{}
	out := newFakeOut()
	f := NewFollower(Deps{Host: host, Open: func(string, int) agentchat.Source { return chat }, Speech: &fakeSpeech{}}, "p")
	defer f.Close()
	f.Attach(out)
	f.Poll()
	host.agent("golem", "working", "", time.Now())
	f.Poll()
	host.agent("golem", "done", "", time.Now())
	chat.add("u1", "user", "Q")
	chat.add("a1", "assistant", "Dit.\n## T\nÉcrit.")
	f.Poll()
	if got := out.wait(t, 3); !slices.Equal(got, []string{"Dit.", "T", "Écrit."}) {
		t.Fatalf("said %q", got)
	}
	out.quiet(t, 3)
}
