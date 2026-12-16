package remote

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"time"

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

// maxLiveRecord is the longest live recording: 60 s of 16-bit mono PCM at
// liveRate.
const maxLiveRecord = 60 * liveRate * 2

// warmWAV is a tenth of a second of silence, transcribed when a car mode
// starts so that gladyss loads its model before the first words.
var warmWAV = pcmWAV(make([]byte, liveRate/10*2), liveRate)

// warmTimeout bounds the warm-up: loading the model takes a few seconds.
const warmTimeout = 30 * time.Second

// connVoiceOut is the voiceOut of a phone's connection.
type connVoiceOut struct{ w io.Writer }

func (o connVoiceOut) audio(m AudioMsg) error        { return writeFrame(o.w, wAudio, m) }
func (o connVoiceOut) stop(m VoiceStopMsg) error     { return writeFrame(o.w, wVoiceStop, m) }
func (o connVoiceOut) status(m VoiceStatusMsg) error { return writeFrame(o.w, wVoiceStatus, m) }

// follower returns the car mode follower of device, nil if none.
func (r *Remote) follower(device string) *voiceFollower {
	r.voiceMu.Lock()
	defer r.voiceMu.Unlock()
	return r.followers[device]
}

// voiceOn puts device in car mode on pane, its speech going to out. The
// follower of a phone coming back on the same pane is kept, with what it
// gathered meanwhile; another pane replaces it.
func (r *Remote) voiceOn(device, pane string, out voiceOut) {
	if r.voice == nil {
		return
	}
	r.voiceMu.Lock()
	f := r.followers[device]
	if f != nil && f.pane != pane {
		r.voiceMu.Unlock()
		f.close()
		r.voiceMu.Lock()
		f = r.followers[device]
	}
	fresh := f == nil
	every := r.voiceEvery
	if every <= 0 {
		every = voicePoll
	}
	if fresh {
		svc := r.voiceSvc
		if svc == nil {
			svc = noVoice{}
		}
		var nf *voiceFollower
		nf = newVoiceFollower(voiceFollowerDeps{
			reg:    r.voice,
			host:   r.host,
			source: func(name string, pid int) ChatSource { return r.chatSource(name, pid, pane) },
			svc:    svc,
			onClose: func() {
				r.voiceMu.Lock()
				if r.followers[device] == nf {
					delete(r.followers, device)
				}
				r.voiceMu.Unlock()
			},
		}, device, pane)
		if r.followers == nil {
			r.followers = map[string]*voiceFollower{}
		}
		r.followers[device] = nf
		f = nf
	}
	r.voiceMu.Unlock()
	r.voice.set(device, pane, true)
	if fresh {
		f.poll() // the transcript as it is now is history
		go f.run(every)
		if svc := r.voiceSvc; svc != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), warmTimeout)
				defer cancel()
				_, _ = svc.Transcribe(ctx, warmWAV)
			}()
		}
	}
	f.attach(out)
	if r.host.Foreground(pane) != "codex" && !voicehook.Installed(filepath.Join(r.chatHome, "settings.json")) {
		_ = out.status(VoiceStatusMsg{Kind: "nohook"})
	}
	if r.voiceSvc == nil {
		_ = out.status(VoiceStatusMsg{Kind: "down"})
	}
}

// voiceOff ends device's car mode on pane.
func (r *Remote) voiceOff(device, pane string) {
	if f := r.follower(device); f != nil && f.pane == pane {
		f.close()
	}
	if r.voice != nil {
		r.voice.set(device, pane, false)
	}
}

// voiceLost notes that device's connection out is gone: its follower keeps
// gathering for voiceGrace. A follower already given to a newer connection
// of the device stays with it.
func (r *Remote) voiceLost(device string, out voiceOut) {
	f := r.follower(device)
	if f == nil {
		return
	}
	f.mu.Lock()
	mine := f.out == out
	f.mu.Unlock()
	if !mine {
		return
	}
	f.detach()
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
	list := make([]*voiceFollower, 0, len(r.followers))
	for _, f := range r.followers {
		list = append(list, f)
	}
	r.voiceMu.Unlock()
	for _, f := range list {
		f.close()
	}
}

// noVoice is the voice service when none is configured.
type noVoice struct{}

func (noVoice) Speak(context.Context, string, func([]byte, int) error) (int, error) {
	return 0, errVoiceDown
}
func (noVoice) Transcribe(context.Context, []byte) (string, error) { return "", errVoiceDown }
func (noVoice) TranscribeLive(context.Context, int, func(string)) liveTranscription {
	return noLive{}
}

// transcribeTimeout bounds the transcription of one recording: up to 60 s
// of speech, which gladyss reads at about 1.2 times real time on the CPU.
const transcribeTimeout = 2 * time.Minute

// recording is a recording being received from the phone.
type recording struct {
	id      uint32
	next    int // the Seq expected next
	data    []byte
	refused bool // too long or out of order: answered "empty" at the end

	isLive bool              // raw PCM at liveRate, sent as the user speaks
	live   liveTranscription // its transcription on the way, nil if none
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
	pane, text string
	err        error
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
