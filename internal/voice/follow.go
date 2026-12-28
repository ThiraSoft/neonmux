package voice

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
)

// PollEvery is how often a follower reads the transcript and the agents: the
// same pace as the phone's reading view.
const PollEvery = time.Second

// Host is what a follower reads of the terminals.
type Host interface {
	Foreground(pane string) string // the foreground program's name
	ForegroundPid(pane string) int // its process (group)
}

// Agent is the state of the agent of a pane, as its terminal reports it.
type Agent struct {
	State string // working, blocked, done, error
	Kind  string // what a blocked agent waits for: permission, question, auth
	Since time.Time
}

// Pane is a pane whose agent can be announced.
type Pane struct {
	Key, Name string
	Agent     *Agent // nil: no agent
}

// Audio is a piece of a spoken sentence. The last one of a sentence has End
// set and no Data.
type Audio struct {
	Seq  uint32 // the sentence, counted from 1
	Rate int
	Data []byte // 16-bit mono PCM
	End  bool
}

// Out is where a follower's speech goes: the phone's connection, or the
// desktop's speakers. Its methods are called by one goroutine at a time.
type Out interface {
	// Audio plays or sends a piece. It may block while it plays; it returns
	// when ctx ends (the sentence is skipped or hushed).
	Audio(ctx context.Context, a Audio) error
	// Stop drops what is left of sentence seq.
	Stop(seq uint32) error
	// Down reports that the voice service failed.
	Down() error
}

// The kinds of announcements about the agents of the panes.
const (
	AnnounceWaiting = "waiting" // it waits for an answer, a permission or a login
	AnnounceDone    = "done"
	AnnounceError   = "error"
)

// Announces are all of them.
var Announces = []string{AnnounceWaiting, AnnounceDone, AnnounceError}

// Deps are the follower's links to the rest of the program.
type Deps struct {
	Host   Host
	Open   func(name string, pid int) agentchat.Source // the reader of an agent
	Speech Service
	// Panes lists the panes whose agents are announced when they wait,
	// finish or fail. nil: no announcements.
	Panes func() []Pane
	// Announce lists the kinds of announcements made: nil for all, empty
	// for none.
	Announce []string
	// Turn says whether the user's message entryID asked for a spoken
	// answer: the whole answer is read then, else only its start (up to
	// code, a table or a heading). nil: every answer is read whole.
	Turn func(entryID string) bool
	// Grace is how long the follower outlives its Out: what comes meanwhile
	// is kept as text and said when an Out is back. 0: forever.
	Grace   time.Duration
	Now     func() time.Time
	OnClose func() // called once, when the follower closes
}

// errOut marks a failure of the Out, not the voice service.
var errOut = errors.New("voice output gone")

// Follower reads one pane's agent out loud: its new assistant messages, and
// the other agents that finish or wait.
type Follower struct {
	pane string
	deps Deps

	mu         sync.Mutex
	wake       *sync.Cond
	out        Out       // nil while away
	detachedAt time.Time // when out went away
	sentences  []string
	announces  []string
	gap        []string // announcements made while out was away
	cancel     context.CancelFunc
	seq        uint32
	down       bool // Down was reported, and nothing was said since
	hushed     bool // the answer being said was stopped: silent until the next user message
	muted      bool // nothing new is queued
	closed     bool
	stopTick   chan struct{}

	// The poll's own state, only touched under pollMu.
	pollMu      sync.Mutex
	chat        agentchat.Source
	codexThread string
	pid         int
	started     bool
	seen        map[string]bool
	full        bool
	agents      map[string]Agent
	agentsSet   bool
}

// NewFollower starts the follower of pane; nothing is said until Attach.
// Poll is the caller's to run (Run does it every interval).
func NewFollower(deps Deps, pane string) *Follower {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Speech == nil {
		deps.Speech = None{}
	}
	f := &Follower{pane: pane, deps: deps, stopTick: make(chan struct{})}
	f.wake = sync.NewCond(&f.mu)
	go f.speaker()
	return f
}

// Pane returns the pane followed.
func (f *Follower) Pane() string { return f.pane }

// Run polls every interval until the follower closes.
func (f *Follower) Run(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-f.stopTick:
			return
		case <-t.C:
			f.Poll()
		}
	}
}

// Attach gives the follower its Out, and says first what happened while it
// was away.
func (f *Follower) Attach(out Out) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out, f.detachedAt = out, time.Time{}
	if len(f.gap) > 0 {
		f.announces = append([]string{gapSentence(f.gap)}, f.announces...)
		f.gap = nil
	}
	f.wake.Broadcast()
}

// Detach notes that out is gone, if it is the follower's, and says whether
// it was.
func (f *Follower) Detach(out Out) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.out == nil || f.out != out {
		return false
	}
	f.out, f.detachedAt = nil, f.deps.Now()
	if f.cancel != nil {
		f.cancel()
	}
	return true
}

// Skip stops the sentence being said; the next one follows.
func (f *Follower) Skip() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cancel != nil {
		f.cancel()
	}
}

// Hush stops the answer being said for good: what is left to say is
// dropped, the Out stops playing, and the rest of that answer stays silent
// until the user's next message.
func (f *Follower) Hush() {
	f.mu.Lock()
	f.sentences, f.announces = nil, nil
	f.hushed = true
	if f.cancel != nil {
		f.cancel()
	}
	out, seq := f.out, f.seq
	f.mu.Unlock()
	if out != nil {
		_ = out.Stop(seq)
	}
}

// SetMuted stops queuing what is new, and drops what is queued; unmuted, the
// follower goes on with the next message, the ones said meanwhile are lost.
func (f *Follower) SetMuted(muted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.muted = muted
	if muted {
		f.sentences, f.announces, f.gap = nil, nil, nil
		if f.cancel != nil {
			f.cancel()
		}
	}
}

// Close stops the follower for good.
func (f *Follower) Close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	if f.cancel != nil {
		f.cancel()
	}
	close(f.stopTick)
	f.wake.Broadcast()
	f.mu.Unlock()
	if f.deps.OnClose != nil {
		f.deps.OnClose()
	}
}

// Poll reads what is new: the pane's transcript and the other agents. A
// follower away for longer than Grace closes.
func (f *Follower) Poll() {
	f.mu.Lock()
	closed := f.closed
	expired := f.deps.Grace > 0 && !f.detachedAt.IsZero() && f.deps.Now().Sub(f.detachedAt) >= f.deps.Grace
	f.mu.Unlock()
	if closed {
		return
	}
	if expired {
		f.Close()
		return
	}
	f.pollMu.Lock()
	defer f.pollMu.Unlock()
	f.pollChat()
	if f.deps.Panes != nil {
		f.pollAgents()
	}
}

// pollChat queues the spoken part of each new assistant entry. The first
// read of a session is history: it is only noted.
func (f *Follower) pollChat() {
	name := f.deps.Host.Foreground(f.pane)
	if !agentchat.Has(name) {
		f.chat = nil // the agent left; one started again is a new session
		return
	}
	pid := f.deps.Host.ForegroundPid(f.pane)
	if f.chat == nil || pid != f.pid {
		f.chat, f.pid, f.started = f.deps.Open(name, pid), pid, false
	}
	if f.chat == nil {
		return
	}
	list, changed, err := f.chat.Entries()
	if err != nil {
		return
	}
	// Resuming another Codex thread keeps the TUI process alive.
	if th := agentchat.Thread(f.chat); th != f.codexThread {
		f.codexThread = th
		f.started = false
	}
	if !f.started {
		f.seen = make(map[string]bool, len(list))
		for _, e := range list {
			f.seen[e.ID] = true
		}
		f.started = true
		return
	}
	if !changed {
		return
	}
	var say []string
	seen := make(map[string]bool, len(list))
	f.mu.Lock()
	hushed := f.hushed
	f.mu.Unlock()
	sawUser := false
	for _, e := range list {
		seen[e.ID] = true
		if f.seen[e.ID] {
			continue
		}
		switch e.Role {
		case "user":
			f.full = f.deps.Turn == nil || f.deps.Turn(e.ID)
			hushed, sawUser = false, true
		case "assistant":
			if !hushed {
				// Codex and Gemini have no hook to ask for a spoken answer: theirs are read whole.
				say = append(say, Sentences(SpokenText(e.Text, f.full || name == "codex" || name == "agy"))...)
			}
		}
	}
	f.seen = seen
	f.mu.Lock()
	if sawUser {
		f.hushed = false
	} else if f.hushed {
		say = nil // hushed while this poll read the transcript
	}
	if len(say) == 0 || f.muted || f.closed {
		f.mu.Unlock()
		return
	}
	f.sentences = append(f.sentences, say...)
	f.wake.Broadcast()
	f.mu.Unlock()
}

// pollAgents announces the other panes' agents that start waiting, finish or
// fail, and the followed pane's agent that starts waiting (its menu is not
// in what is read out; its end is). The first look only takes note.
func (f *Follower) pollAgents() {
	cur := map[string]Agent{}
	var say []string
	for _, p := range f.deps.Panes() {
		if p.Agent == nil {
			continue
		}
		cur[p.Key] = *p.Agent
		if !f.agentsSet {
			continue
		}
		name := p.Name
		if name == "" {
			name = p.Key
		}
		if p.Key == f.pane && p.Agent.State != "blocked" {
			continue
		}
		if !f.announced(p.Agent.State) {
			continue
		}
		if a := announcement(f.agents[p.Key], *p.Agent, name); a != "" {
			say = append(say, a)
		}
	}
	f.agents, f.agentsSet = cur, true
	if len(say) == 0 {
		return
	}
	f.mu.Lock()
	switch {
	case f.muted || f.closed:
	case f.out == nil:
		f.gap = append(f.gap, say...)
	default:
		f.announces = append(f.announces, say...)
		f.wake.Broadcast()
	}
	f.mu.Unlock()
}

// announced says whether an agent getting to state is announced.
func (f *Follower) announced(state string) bool {
	if state == "blocked" {
		state = AnnounceWaiting
	}
	return f.deps.Announce == nil || slices.Contains(f.deps.Announce, state)
}

// announcement is the sentence for an agent that went from prev to cur, or
// "" when there is nothing to say.
func announcement(prev, cur Agent, name string) string {
	switch cur.State {
	case "blocked":
		if prev.State == "blocked" && prev.Since.Equal(cur.Since) {
			return ""
		}
		switch cur.Kind {
		case "permission":
			return name + " attend une permission"
		case "question":
			return name + " a une question"
		case "auth":
			return name + " attend une connexion"
		}
		return name + " attend"
	case "done":
		if prev.State != "done" {
			return name + " a fini"
		}
	case "error":
		if prev.State != "error" {
			return name + " a échoué"
		}
	}
	return ""
}

// gapSentence groups the announcements made while the Out was away.
func gapSentence(list []string) string {
	s := list[len(list)-1]
	if len(list) > 1 {
		s = strings.Join(list[:len(list)-1], ", ") + " et " + s
	}
	return "Pendant la coupure, " + s + "."
}

// speaker says the queue, one sentence at a time: announcements first, but
// never in the middle of a sentence.
func (f *Follower) speaker() {
	for {
		f.mu.Lock()
		for !f.closed && (f.out == nil || len(f.announces)+len(f.sentences) == 0) {
			f.wake.Wait()
		}
		if f.closed {
			f.mu.Unlock()
			return
		}
		announce := len(f.announces) > 0
		var text string
		if announce {
			text, f.announces = f.announces[0], f.announces[1:]
		} else {
			text, f.sentences = f.sentences[0], f.sentences[1:]
		}
		ctx, cancel := context.WithCancel(context.Background())
		f.cancel = cancel
		f.seq++
		seq, out := f.seq, f.out
		f.mu.Unlock()

		rate, err := f.deps.Speech.Speak(ctx, text, func(pcm []byte, rate int) error {
			if err := out.Audio(ctx, Audio{Seq: seq, Rate: rate, Data: pcm}); err != nil {
				return errors.Join(errOut, err)
			}
			return nil
		})
		if err == nil {
			if out.Audio(ctx, Audio{Seq: seq, Rate: rate, End: true}) != nil {
				err = errOut
			}
		}
		cancelled := ctx.Err() != nil
		cancel()

		f.mu.Lock()
		f.cancel = nil
		var report Out
		switch {
		case err == nil:
			f.down = false
		case f.out == nil && (cancelled || errors.Is(err, errOut)):
			// The Out went away mid-sentence: say it again when it is back.
			if announce {
				f.gap = append([]string{text}, f.gap...)
			} else {
				f.sentences = append([]string{text}, f.sentences...)
			}
		case cancelled || errors.Is(err, errOut):
			// skip, flush or close.
		case !f.down:
			f.down, report = true, f.out
		}
		f.mu.Unlock()
		if report != nil {
			_ = report.Down()
		}
	}
}
