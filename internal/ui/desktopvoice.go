package ui

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/hajimehoshi/ebiten/v2/audio"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
	"github.com/ThiraSoft/neonmux/internal/voice"
)

// A terminal pane can read its agent's answers aloud (tts.pane), with the
// same follower as the phone's car mode and the voice service of the config.
// One sentence plays at a time, all panes together.

// paneTTS is the panes' speech, shared by them.
type paneTTS struct {
	muted bool          // tts.mute: every pane silent
	svc   voice.Service // made at the first use
	slot  chan struct{} // held by the sentence playing
}

// paneHost is the voice.Host of one pane: its backend, whatever the pane key.
type paneHost struct{ s termBackend }

func (h paneHost) Foreground(string) string { return h.s.ForegroundName() }
func (h paneHost) ForegroundPid(string) int { return h.s.ForegroundPgid() }

// stopSpeech ends the pane's speech, if any.
func (p *TermPane) stopSpeech() {
	if p.speech != nil {
		p.speech.Close()
		p.speech = nil
	}
}

// togglePaneSpeech turns the focused pane's speech on or off.
func (a *App) togglePaneSpeech() {
	p := a.focusedTerm()
	if p == nil || p.s == nil || p.Done() {
		a.toast("TTS needs a running terminal pane", a.theme.Warn)
		return
	}
	if p.speech != nil {
		p.stopSpeech()
		a.toast("Pane TTS off", a.theme.Dim)
		return
	}
	if muted || a.cfg.VoiceURL == "" {
		a.toast("TTS unavailable: no sound or no voice_url", a.theme.Warn)
		return
	}
	if !a.openTTS() {
		return
	}
	backend := p.s
	term := backend.Terminal()
	dirs := agentchat.DefaultDirs()
	var f *voice.Follower
	f = voice.NewFollower(voice.Deps{
		Host: paneHost{backend},
		Open: func(name string, pid int) agentchat.Source {
			return agentchat.Open(name, pid, dirs, term.Title)
		},
		Speech: a.tts.svc,
	}, p.key)
	f.SetMuted(a.tts.muted)
	f.Attach(&speakerOut{slot: a.tts.slot, down: func() {
		a.post(func() {
			if p.speech == f {
				a.toast("TTS: voice service unavailable", a.theme.Warn)
			}
		})
	}})
	p.speech = f
	go func() {
		f.Poll() // the conversation as it is now is history
		f.Run(voice.PollEvery)
	}()
	a.toast("Pane TTS on", a.theme.Accent2)
}

// openTTS makes the voice service at its first use, and says whether it is there.
func (a *App) openTTS() bool {
	if a.tts.svc != nil {
		return true
	}
	svc, err := voice.New(a.cfg.Voice())
	if err != nil {
		a.toast("TTS: "+err.Error(), a.theme.Warn)
		return false
	}
	a.tts.svc, a.tts.slot = svc, make(chan struct{}, 1)
	return true
}

// toggleLightVoice switches the machine between its two voices, the phone's
// car mode included.
func (a *App) toggleLightVoice() {
	if !a.openTTS() {
		return
	}
	sw, ok := a.tts.svc.(voice.Switcher)
	if !ok || !sw.HasLight() {
		a.toast("No light voice: set voice_light in the config", a.theme.Warn)
		return
	}
	light := !sw.Light()
	if err := sw.SetLight(light); err != nil {
		a.toast("TTS: "+err.Error(), a.theme.Warn)
		return
	}
	if light {
		a.toast("Light voice, the graphics card is freed", a.theme.Accent2)
	} else {
		a.toast("Usual voice", a.theme.Accent2)
	}
}

// toggleSpeechMute silences every pane's speech, or lets it speak again.
func (a *App) toggleSpeechMute() {
	a.tts.muted = !a.tts.muted
	for _, p := range a.panes {
		if t, ok := p.(*TermPane); ok && t.speech != nil {
			t.speech.SetMuted(a.tts.muted)
		}
	}
	if a.tts.muted {
		a.toast("TTS muted in all panes", a.theme.Warn)
	} else {
		a.toast("TTS unmuted", a.theme.Accent2)
	}
}

// speakerOut is the voice.Out of a pane: the speakers. A sentence starts
// playing with its first piece; its End returns once it is heard.
type speakerOut struct {
	slot chan struct{} // the panes' slot, held while a sentence plays
	down func()

	mu     sync.Mutex
	seq    uint32 // the sentence playing, 0 for none
	src    *pcmStream
	player *audio.Player
	rs     resampler
	stop   func() bool // unregisters the release on the sentence's end
}

func (o *speakerOut) Audio(ctx context.Context, a voice.Audio) error {
	if a.Seq != o.current() {
		o.release()
		if err := o.start(ctx, a.Seq, a.Rate); err != nil {
			return err
		}
	}
	o.mu.Lock()
	src, player := o.src, o.player
	if src == nil {
		o.mu.Unlock()
		return ctx.Err() // released: the sentence ended
	}
	if len(a.Data) > 0 {
		src.write(o.rs.stereo(a.Data))
	}
	o.mu.Unlock()
	if !a.End {
		return nil
	}
	src.close()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for player.IsPlaying() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	o.release()
	return nil
}

// current returns the sentence playing.
func (o *speakerOut) current() uint32 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.seq
}

// start waits for the slot, then plays sentence seq at rate as it comes.
// The sentence's context ending releases it.
func (o *speakerOut) start(ctx context.Context, seq uint32, rate int) error {
	if rate < 1000 || rate > 192000 {
		return fmt.Errorf("invalid speech sample rate: %d", rate)
	}
	select {
	case o.slot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	src := &pcmStream{}
	player, err := audioContext().NewPlayer(src)
	if err != nil {
		<-o.slot
		return err
	}
	o.mu.Lock()
	o.seq, o.src, o.player = seq, src, player
	o.rs = newResampler(rate, sampleRate)
	o.mu.Unlock()
	player.Play()
	stop := context.AfterFunc(ctx, o.release)
	o.mu.Lock()
	o.stop = stop
	o.mu.Unlock()
	return nil
}

// release stops the sentence playing, if any, and frees the slot.
func (o *speakerOut) release() {
	o.mu.Lock()
	src, player, stop := o.src, o.player, o.stop
	o.seq, o.src, o.player, o.stop = 0, nil, nil, nil
	o.mu.Unlock()
	if src == nil {
		return
	}
	if stop != nil {
		stop()
	}
	src.close() // EOF for the mixer, which must never wait on a source
	_ = player.Close()
	<-o.slot
}

// Stop drops what is left of the sentence.
func (o *speakerOut) Stop(uint32) error {
	o.release()
	return nil
}

// Down reports that the voice service failed.
func (o *speakerOut) Down() error {
	o.down()
	return nil
}

// pcmStream is a player's source fed as the speech comes. The mixer reads
// every player in one loop: Read never blocks, it gives what there is (none
// while the next piece is on its way) and EOF once closed and drained.
type pcmStream struct {
	mu     sync.Mutex
	buf    []byte
	closed bool
}

func (s *pcmStream) write(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.buf = append(s.buf, b...)
	}
}

func (s *pcmStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

func (s *pcmStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.buf) == 0 {
		if s.closed {
			return 0, io.EOF
		}
		return 0, nil
	}
	n := copy(p[:min(len(p), len(s.buf))/4*4], s.buf) // whole frames
	if n == 0 && s.closed {
		return 0, io.EOF
	}
	s.buf = s.buf[n:]
	return n, nil
}

// resampler turns 16-bit mono PCM into the audio context's 16-bit stereo,
// by linear interpolation, one piece after the other. Positions are counted
// in whole numbers: the pieces give the same samples as the whole.
type resampler struct {
	in, out int   // sample rates
	k       int64 // output samples made
	base    int64 // input index of prev; the piece starts at base+1
	prev    int16 // the last sample of the previous piece
	started bool
	odd     []byte // a byte left over from the previous piece
}

func newResampler(in, out int) resampler { return resampler{in: in, out: out} }

func (r *resampler) stereo(pcm []byte) []byte {
	if len(r.odd) > 0 {
		pcm = append(r.odd, pcm...)
		r.odd = nil
	}
	if len(pcm)%2 == 1 {
		r.odd = []byte{pcm[len(pcm)-1]}
		pcm = pcm[:len(pcm)-1]
	}
	n := int64(len(pcm) / 2)
	if n == 0 {
		return nil
	}
	if !r.started {
		// The first sample is its own prev: input index 0 is base+1.
		r.started = true
		r.prev = int16(binary.LittleEndian.Uint16(pcm))
		r.base = -1
	}
	sample := func(i int64) int64 { // 0 is prev, 1..n the piece
		if i == 0 {
			return int64(r.prev)
		}
		return int64(int16(binary.LittleEndian.Uint16(pcm[2*(i-1):])))
	}
	in, out := int64(r.in), int64(r.out)
	buf := make([]byte, 0, (n*out/in+2)*4)
	for {
		num := r.k * in
		i := num/out - r.base // local index, between prev and the piece
		if i >= n {
			break
		}
		f := num % out
		v := int16(sample(i) + (sample(i+1)-sample(i))*f/out)
		buf = binary.LittleEndian.AppendUint16(buf, uint16(v))
		buf = binary.LittleEndian.AppendUint16(buf, uint16(v))
		r.k++
	}
	r.base += n
	r.prev = int16(binary.LittleEndian.Uint16(pcm[2*(n-1):]))
	return buf
}
