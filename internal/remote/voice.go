package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ThiraSoft/neonmux/internal/voice"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
	"github.com/ThiraSoft/neonmux/internal/voicehook"
)

// voiceGrace is how long a device's voice flag outlives its connection: in a
// car the network drops often, and the phone sets the flag again when it
// comes back.
const voiceGrace = 5 * time.Minute

// voiceDevice is the voice state of one phone in car mode.
type voiceDevice struct {
	pane   string
	lostAt time.Time // zero while connected
}

// voiceTurn is the last user message seen on a pane, and whether Claude got
// the voice instruction for it.
type voiceTurn struct {
	id   string
	full bool
}

// voiceRegistry knows which panes are in car mode, by device, and which turns
// of their agent received the voice instruction (the hook said yes).
type voiceRegistry struct {
	now func() time.Time

	mu      sync.Mutex
	devices map[string]*voiceDevice
	armed   map[string]bool // pane -> the hook said yes for its next user message
	turns   map[string]voiceTurn
}

// newVoiceRegistry makes an empty registry; now is the clock (tests pass
// their own).
func newVoiceRegistry(now func() time.Time) *voiceRegistry {
	if now == nil {
		now = time.Now
	}
	return &voiceRegistry{
		now:     now,
		devices: map[string]*voiceDevice{},
		armed:   map[string]bool{},
		turns:   map[string]voiceTurn{},
	}
}

// set puts the device's voice flag on pane (moving it from any other pane)
// or, with on false, takes it off that pane.
func (r *voiceRegistry) set(device, pane string, on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on {
		r.devices[device] = &voiceDevice{pane: pane}
		return
	}
	if d := r.devices[device]; d != nil && d.pane == pane {
		delete(r.devices, device)
	}
}

// lost notes that the device's connection is gone.
func (r *voiceRegistry) lost(device string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.devices[device]; d != nil {
		d.lostAt = r.now()
	}
}

// back notes that the device is connected again.
func (r *voiceRegistry) back(device string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.devices[device]; d != nil {
		d.lostAt = time.Time{}
	}
}

// active says whether a device has its flag on pane, connected or lost for
// less than voiceGrace. A device lost for longer is forgotten.
func (r *voiceRegistry) active(pane string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	on := false
	for id, d := range r.devices {
		if !d.lostAt.IsZero() && now.Sub(d.lostAt) >= voiceGrace {
			delete(r.devices, id)
			continue
		}
		if d.pane == pane {
			on = true
		}
	}
	return on
}

// arm notes that the hook gave the voice instruction for the next user
// message on pane.
func (r *voiceRegistry) arm(pane string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.armed[pane] = true
}

// turn is called when a new user entry shows in pane's transcript: it says
// whether that turn got the voice instruction, and disarms the pane. The same
// entry asked twice gets the same answer.
func (r *voiceRegistry) turn(pane, userEntryID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.turns[pane]; ok && t.id == userEntryID && userEntryID != "" {
		return t.full
	}
	full := r.armed[pane]
	delete(r.armed, pane)
	r.turns[pane] = voiceTurn{id: userEntryID, full: full}
	return full
}

// VoiceAsk answers the voice hook of pane: true if a phone is in car mode on
// it, and then the next user message on pane is a voice turn.
func (r *Remote) VoiceAsk(pane string) bool {
	if r == nil || r.voice == nil || !r.voice.active(pane) {
		return false
	}
	r.voice.arm(pane)
	return true
}

// maxRecord is the largest recording a phone may send: 60 s of 16-bit mono
// PCM at 16 kHz, and the 44 bytes of the WAV header.
const maxRecord = 60*16000*2 + 44

// liveRate is the sample rate of the phone's live recordings.
const liveRate = 24000

// maxLiveRecord is the longest live recording: 60 s of 16-bit mono PCM at
// liveRate.
const maxLiveRecord = 60 * liveRate * 2

// warmTimeout bounds the warm-up: loading the model takes a few seconds.
const warmTimeout = 30 * time.Second

// connVoiceOut is the voice.Out of a phone's connection.
type connVoiceOut struct{ w io.Writer }

func (o connVoiceOut) Audio(_ context.Context, a voice.Audio) error {
	return writeFrame(o.w, wAudio, AudioMsg{Seq: a.Seq, Rate: a.Rate, Data: a.Data, End: a.End})
}
func (o connVoiceOut) Stop(seq uint32) error {
	return writeFrame(o.w, wVoiceStop, VoiceStopMsg{Seq: seq})
}
func (o connVoiceOut) Down() error { return o.status(VoiceStatusMsg{Kind: "down"}) }
func (o connVoiceOut) status(m VoiceStatusMsg) error {
	return writeFrame(o.w, wVoiceStatus, m)
}

// voicePick is the voice the machine speaks with and the model it listens
// with, nil when there is no choice of either.
func (r *Remote) voicePick() *VoicePickMsg {
	sw, ok := r.voiceSvc.(voice.Switcher)
	if !ok {
		return nil
	}
	m := &VoicePickMsg{}
	if labels := sw.Labels(); len(labels) > 1 {
		m.Label, m.Labels = sw.Label(), labels
		m.Light = m.Label != labels[0]
	}
	if stts := sw.Transcriptions(); len(stts) > 1 {
		m.STT, m.STTs = sw.Transcription(), stts
	}
	if m.Labels == nil && m.STTs == nil {
		return nil
	}
	return m
}

// follower returns the car mode follower of device, nil if none.
func (r *Remote) follower(device string) *voice.Follower {
	r.voiceMu.Lock()
	defer r.voiceMu.Unlock()
	return r.followers[device]
}

// voiceOn puts device in car mode on pane, its speech going to out. The
// follower of a phone coming back on the same pane is kept, with what it
// gathered meanwhile; another pane replaces it.
func (r *Remote) voiceOn(device, pane string, out connVoiceOut) {
	if r.voice == nil {
		return
	}
	r.voiceMu.Lock()
	f := r.followers[device]
	if f != nil && f.Pane() != pane {
		r.voiceMu.Unlock()
		f.Close()
		r.voiceMu.Lock()
		f = r.followers[device]
	}
	fresh := f == nil
	every := r.voiceEvery
	if every <= 0 {
		every = voice.PollEvery
	}
	if fresh {
		var nf *voice.Follower
		nf = voice.NewFollower(voice.Deps{
			Host:     r.host,
			Open:     func(name string, pid int) agentchat.Source { return r.chatSource(name, pid, pane) },
			Speech:   r.voiceSvc,
			Panes:    r.voicePanes,
			Announce: r.cfg.Announce,
			Turn:     func(entryID string) bool { return r.voice.turn(pane, entryID) },
			Grace:    voiceGrace,
			Now:      r.voice.now,
			OnClose: func() {
				r.voice.set(device, pane, false)
				r.voiceMu.Lock()
				if r.followers[device] == nf {
					delete(r.followers, device)
				}
				r.voiceMu.Unlock()
			},
		}, pane)
		if r.followers == nil {
			r.followers = map[string]*voice.Follower{}
		}
		r.followers[device] = nf
		f = nf
	}
	r.voiceMu.Unlock()
	r.voice.set(device, pane, true)
	if fresh {
		f.Poll() // the transcript as it is now is history
		go f.Run(every)
		if w, ok := r.voiceSvc.(voice.Warmer); ok {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), warmTimeout)
				defer cancel()
				w.Warm(ctx)
			}()
		}
	}
	f.Attach(out)
	if fg := r.host.Foreground(pane); fg != "codex" && fg != "agy" && !voicehook.Installed(filepath.Join(r.chatDirs.Claude, "settings.json")) {
		_ = out.status(VoiceStatusMsg{Kind: "nohook"})
	}
	if r.voiceSvc == nil {
		_ = out.Down()
	}
}

// voicePanes are the panes whose agents a car mode announces.
func (r *Remote) voicePanes() []voice.Pane {
	list := r.host.Sessions()
	out := make([]voice.Pane, len(list))
	for i, s := range list {
		out[i] = voice.Pane{Key: s.Key, Name: s.Name}
		if a := s.Agent; a != nil {
			out[i].Agent = &voice.Agent{State: a.State, Kind: a.Kind, Since: a.Since}
		}
	}
	return out
}

// voiceOff ends device's car mode on pane.
func (r *Remote) voiceOff(device, pane string) {
	if f := r.follower(device); f != nil && f.Pane() == pane {
		f.Close()
	}
	if r.voice != nil {
		r.voice.set(device, pane, false)
	}
}

// voiceLost notes that device's connection out is gone: its follower keeps
// gathering for voiceGrace. A follower already given to a newer connection
// of the device stays with it.
func (r *Remote) voiceLost(device string, out connVoiceOut) {
	f := r.follower(device)
	if f == nil || !f.Detach(out) {
		return
	}
	if r.voice != nil {
		r.voice.lost(device)
	}
}

// voiceBack notes that device is connected again.
func (r *Remote) voiceBack(device string) {
	if r.voice != nil {
		r.voice.back(device)
	}
}

// closeVoice ends every car mode (remote control turned off).
func (r *Remote) closeVoice() {
	r.voiceMu.Lock()
	list := make([]*voice.Follower, 0, len(r.followers))
	for _, f := range r.followers {
		list = append(list, f)
	}
	r.voiceMu.Unlock()
	for _, f := range list {
		f.Close()
	}
}

// transcribeTimeout bounds the transcription of one recording: up to 60 s
// of speech, which gladyss reads at about 1.2 times real time on the CPU, and
// several times slower when the machine is busy.
const transcribeTimeout = 5 * time.Minute

// recording is a recording being received from the phone.
type recording struct {
	id      uint32
	next    int // the Seq expected next
	data    []byte
	refused bool // too long or out of order: answered "empty" at the end

	isLive bool       // raw PCM at liveRate, sent as the user speaks
	live   voice.Live // its transcription on the way, nil if none
	job    *voiceJob  // what outlives the connection, nil without a Ref
}

// drop ends the live transcription of the recording, if any.
func (rec *recording) drop() {
	if rec != nil && rec.live != nil {
		rec.live.Abort()
		rec.live = nil
	}
}

// recordResult is the transcription of a recording, for pane.
type recordResult struct {
	id         uint32
	pane, text string
	err        error
	need       bool // the phone asked, and its audio is needed
}

// hushAfter is the silence that ends a recording (HUSH_MS in voice.js).
const hushAfter = 4 * time.Second

// errCut: the connection dropped before the end of the message.
var errCut = errors.New("recording cut")

// voiceJob is a message of the phone from its first piece to its text. It
// outlives the connection: the phone that comes back asks for the text rather
// than send the sound again.
type voiceJob struct {
	ref  string
	at   time.Time
	once sync.Once
	done chan struct{} // closed once text and err are set
	text string
	err  error

	mu   sync.Mutex
	live voice.Live
	hush string // the words, once hushAfter of silence followed them
}

// partial notes the words understood so far.
func (j *voiceJob) partial(text string, silence time.Duration) {
	if silence < hushAfter || strings.TrimSpace(text) == "" {
		return
	}
	j.mu.Lock()
	j.hush = text
	j.mu.Unlock()
}

func (j *voiceJob) hushed() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hush
}

// finish runs f for the text, whatever happens to the connection. Only the
// first call counts.
func (j *voiceJob) finish(f func(context.Context) (string, error)) {
	j.once.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), transcribeTimeout)
			defer cancel()
			start := time.Now()
			j.text, j.err = f(ctx)
			logMessage(j.ref, "transcribed in %.1f s: %d characters, error %v", time.Since(start).Seconds(), len(j.text), j.err)
			close(j.done)
		}()
	})
}

// orphan ends a message whose connection is gone. The silence after it says
// that it was all there, even if the phone never knew; else it is errCut.
func (j *voiceJob) orphan() {
	j.finish(func(ctx context.Context) (string, error) {
		j.mu.Lock()
		live := j.live
		j.mu.Unlock()
		if live == nil {
			return "", errCut
		}
		defer live.Abort()
		if text := j.hushed(); text != "" {
			return text, nil
		}
		// The transcription may be late: the silence can still be in it.
		text, err := live.Finish(ctx)
		if err != nil || j.hushed() == "" {
			return "", errCut
		}
		return text, nil
	})
}

// logMessage traces what becomes of a message of the phone, without its words.
func logMessage(ref, format string, args ...any) {
	if ref == "" {
		return
	}
	// The phone chose it: quoted, and only its start.
	log.Printf("voice message %.10q: %s", ref, fmt.Sprintf(format, args...))
}

// voiceJobs are the messages of the last typedKeep, by device and Ref.
type voiceJobs struct {
	mu   sync.Mutex
	list map[string]*voiceJob
}

func (v *voiceJobs) start(device, ref string, now time.Time) *voiceJob {
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, j := range v.list {
		if now.Sub(j.at) >= typedKeep {
			delete(v.list, k)
		}
	}
	if v.list == nil {
		v.list = map[string]*voiceJob{}
	}
	j := &voiceJob{ref: ref, at: now, done: make(chan struct{})}
	v.list[device+"/"+ref] = j
	return j
}

func (v *voiceJobs) get(device, ref string) *voiceJob {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.list[device+"/"+ref]
}

// typedKeep is how long the ID of a text typed is remembered: longer than the
// phone keeps a message to send it again (KEEP_MS in voice.js).
const typedKeep = 30 * time.Minute

// typedTexts remembers the texts typed lately, so that one sent again after a
// lost connection is not typed twice.
type typedTexts struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

// first says whether device sends the text id for the first time.
func (t *typedTexts) first(device, id string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, at := range t.seen {
		if now.Sub(at) >= typedKeep {
			delete(t.seen, k)
		}
	}
	key := device + "/" + id
	if _, ok := t.seen[key]; ok {
		return false
	}
	if t.seen == nil {
		t.seen = map[string]time.Time{}
	}
	t.seen[key] = now
	return true
}

// has says whether device already sent the text id.
func (t *typedTexts) has(device, id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.seen[device+"/"+id]
	return ok
}

// syncWriter lets several goroutines write whole frames to one stream.
type syncWriter struct {
	io.ReadWriteCloser
	mu sync.Mutex
}

func (w *syncWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ReadWriteCloser.Write(b)
}

// agentBlocked says whether the agent of pane waits on the user (a menu).
func agentBlocked(list []SessionInfo, pane string) bool {
	for _, s := range list {
		if s.Key == pane {
			return s.Agent != nil && s.Agent.State == "blocked"
		}
	}
	return false
}
