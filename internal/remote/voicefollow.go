package remote

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// voicePoll is how often a follower reads the transcript and the agents: the
// same pace as the reading view.
const voicePoll = time.Second

// voiceHost is the part of Host a voice follower reads.
type voiceHost interface {
	Sessions() []SessionInfo
	Foreground(key string) string
	ForegroundPid(key string) int
}

// voiceOut is what the phone's connection provides to a follower.
type voiceOut interface {
	audio(m AudioMsg) error
	stop(m VoiceStopMsg) error
	status(m VoiceStatusMsg) error
}

// voiceFollowerDeps are the follower's links to the rest of the daemon.
type voiceFollowerDeps struct {
	reg     *voiceRegistry
	host    voiceHost
	source  func(name string, pid int) ChatSource
	svc     voiceService
	now     func() time.Time
	onClose func() // called once, when the follower closes
}

// errVoiceOut marks a failure to reach the phone, not the voice service.
var errVoiceOut = errors.New("phone gone")

// voiceFollower reads one pane out loud for one phone in car mode: the new
// assistant messages of its agent, and the other agents that finish or wait.
// It outlives the phone's connection for voiceGrace: what comes meanwhile is
// kept as text and said when the phone is back.
type voiceFollower struct {
	device, pane string
	deps         voiceFollowerDeps

	mu         sync.Mutex
	wake       *sync.Cond
	out        voiceOut  // nil while the phone is away
	detachedAt time.Time // when out went away
	sentences  []string
	announces  []string
	gap        []string // announcements made while the phone was away
	cancel     context.CancelFunc
	seq        uint32
	down       bool // "down" was sent, and nothing was said since
	hushed     bool // the answer being said was stopped: silent until the next user message
	closed     bool
	stopTick   chan struct{}

	// The poll's own state, only touched by poll (one goroutine).
	pollMu      sync.Mutex
	chat        ChatSource
	codexThread string
	pid         int
	started     bool
	seen        map[string]bool
	full        bool
	agents      map[string]AgentInfo
	agentsSet   bool
}

// newVoiceFollower starts the follower's speaker; poll is the caller's to
// run (run does it every voicePoll).
func newVoiceFollower(deps voiceFollowerDeps, device, pane string) *voiceFollower {
	if deps.now == nil {
		deps.now = time.Now
	}
	f := &voiceFollower{device: device, pane: pane, deps: deps, stopTick: make(chan struct{})}
	f.wake = sync.NewCond(&f.mu)
	go f.speaker()
	return f
}

// run polls every interval until the follower closes.
func (f *voiceFollower) run(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-f.stopTick:
			return
		case <-t.C:
			f.poll()
		}
	}
}

// attach gives the follower the phone's connection, and says first what
// happened while it was away.
func (f *voiceFollower) attach(out voiceOut) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out, f.detachedAt = out, time.Time{}
	if len(f.gap) > 0 {
		f.announces = append([]string{gapSentence(f.gap)}, f.announces...)
		f.gap = nil
	}
	f.wake.Broadcast()
}

// detach notes that the phone's connection is gone.
func (f *voiceFollower) detach() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.out == nil {
		return
	}
	f.out, f.detachedAt = nil, f.deps.now()
	if f.cancel != nil {
		f.cancel()
	}
}

// skip stops the sentence being said; the next one follows.
func (f *voiceFollower) skip() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cancel != nil {
		f.cancel()
	}
}

// hush stops the answer being said for good: what is left to say is
// dropped, the phone stops playing, and the rest of that answer stays
// silent until the user's next message (the phone's stop, or its
// microphone).
func (f *voiceFollower) hush() {
	f.mu.Lock()
	f.sentences, f.announces = nil, nil
	f.hushed = true
	if f.cancel != nil {
		f.cancel()
	}
	out, seq := f.out, f.seq
	f.mu.Unlock()
	if out != nil {
		_ = out.stop(VoiceStopMsg{Seq: seq})
	}
}

// close stops the follower for good and takes the device's flag off.
func (f *voiceFollower) close() {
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
	f.deps.reg.set(f.device, f.pane, false)
	if f.deps.onClose != nil {
		f.deps.onClose()
	}
}

// poll reads what is new: the pane's transcript and the other agents. A
// phone away for voiceGrace closes the follower.
func (f *voiceFollower) poll() {
	f.mu.Lock()
	closed := f.closed
	expired := !f.detachedAt.IsZero() && f.deps.now().Sub(f.detachedAt) >= voiceGrace
	f.mu.Unlock()
	if closed {
		return
	}
	if expired {
		f.close()
		return
	}
	f.pollMu.Lock()
	defer f.pollMu.Unlock()
	f.pollChat()
	f.pollAgents()
}

// pollChat queues the spoken part of each new assistant entry. The first
// read of a session is history: it is only noted.
func (f *voiceFollower) pollChat() {
	name := f.deps.host.Foreground(f.pane)
	if !HasChat(name) {
		f.chat = nil // the agent left; one started again is a new session
		return
	}
	pid := f.deps.host.ForegroundPid(f.pane)
	if f.chat == nil || pid != f.pid {
		f.chat, f.pid, f.started = f.deps.source(name, pid), pid, false
	}
	list, changed, err := f.chat.Entries()
	if err != nil {
		return
	}
	// Resuming another Codex thread keeps the TUI process alive.
	if c, ok := f.chat.(*codexChat); ok && c.thread != f.codexThread {
		f.codexThread = c.thread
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
			f.full = f.deps.reg.turn(f.pane, e.ID)
			hushed, sawUser = false, true
		case "assistant":
			if !hushed {
				say = append(say, sentences(spokenText(e.Text, f.full || name == "codex"))...)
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
	if len(say) == 0 {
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
func (f *voiceFollower) pollAgents() {
	cur := map[string]AgentInfo{}
	var say []string
	for _, s := range f.deps.host.Sessions() {
		if s.Agent == nil {
			continue
		}
		cur[s.Key] = *s.Agent
		if !f.agentsSet {
			continue
		}
		name := s.Name
		if name == "" {
			name = s.Key
		}
		if s.Key == f.pane && s.Agent.State != "blocked" {
			continue
		}
		if a := announcement(f.agents[s.Key], *s.Agent, name); a != "" {
			say = append(say, a)
		}
	}
	f.agents, f.agentsSet = cur, true
	if len(say) == 0 {
		return
	}
	f.mu.Lock()
	if f.out == nil {
		f.gap = append(f.gap, say...)
	} else {
		f.announces = append(f.announces, say...)
		f.wake.Broadcast()
	}
	f.mu.Unlock()
}

// announcement is the sentence for an agent that went from prev to cur, or
// "" when there is nothing to say.
func announcement(prev, cur AgentInfo, name string) string {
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

// gapSentence groups the announcements made while the phone was away.
func gapSentence(list []string) string {
	s := list[len(list)-1]
	if len(list) > 1 {
		s = strings.Join(list[:len(list)-1], ", ") + " et " + s
	}
	return "Pendant la coupure, " + s + "."
}

// speaker says the queue, one sentence at a time: announcements first, but
// never in the middle of a sentence.
func (f *voiceFollower) speaker() {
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

		rate, err := f.deps.svc.Speak(ctx, text, func(pcm []byte, rate int) error {
			if err := out.audio(AudioMsg{Seq: seq, Rate: rate, Data: pcm}); err != nil {
				return errors.Join(errVoiceOut, err)
			}
			return nil
		})
		if err == nil {
			if out.audio(AudioMsg{Seq: seq, Rate: rate, End: true}) != nil {
				err = errVoiceOut
			}
		}
		cancelled := ctx.Err() != nil
		cancel()

		f.mu.Lock()
		f.cancel = nil
		var report voiceOut
		switch {
		case err == nil:
			f.down = false
		case f.out == nil && (cancelled || errors.Is(err, errVoiceOut)):
			// The phone went away mid-sentence: say it again when it is back.
			if announce {
				f.gap = append([]string{text}, f.gap...)
			} else {
				f.sentences = append([]string{text}, f.sentences...)
			}
		case cancelled || errors.Is(err, errVoiceOut):
			// skip, flush or close.
		case !f.down:
			f.down, report = true, f.out
		}
		f.mu.Unlock()
		if report != nil {
			_ = report.status(VoiceStatusMsg{Kind: "down"})
		}
	}
}
