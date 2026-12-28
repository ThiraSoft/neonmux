package voice

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// How long Finish waits for more text, or for the final one. It covers
	// loading the model on a busy machine: giving up starts over from zero.
	liveFinalWait = 45 * time.Second
	liveQueueSize = 256 // pieces of PCM a live transcription may fall behind by
)

// PCMWAV returns the 16-bit mono PCM as a WAV file at rate.
func PCMWAV(pcm []byte, rate int) []byte {
	w := make([]byte, 44, 44+len(pcm))
	copy(w[0:], "RIFF")
	binary.LittleEndian.PutUint32(w[4:], uint32(36+len(pcm)))
	copy(w[8:], "WAVE")
	copy(w[12:], "fmt ")
	binary.LittleEndian.PutUint32(w[16:], 16) // size of the fmt chunk
	binary.LittleEndian.PutUint16(w[20:], 1)  // PCM
	binary.LittleEndian.PutUint16(w[22:], 1)  // mono
	binary.LittleEndian.PutUint32(w[24:], uint32(rate))
	binary.LittleEndian.PutUint32(w[28:], uint32(rate*2)) // bytes per second
	binary.LittleEndian.PutUint16(w[32:], 2)              // bytes per sample frame
	binary.LittleEndian.PutUint16(w[34:], 16)             // bits per sample
	copy(w[36:], "data")
	binary.LittleEndian.PutUint32(w[40:], uint32(len(pcm)))
	return append(w, pcm...)
}

// Live is one transcription fed while the user speaks.
type Live interface {
	Write(pcm []byte)                           // queues; never blocks
	Finish(ctx context.Context) (string, error) // ends the audio, waits for the final text
	Abort()                                     // drops it
}

// None is the voice service when none is configured: it is always down.
type None struct{}

func (None) Speak(context.Context, string, func([]byte, int) error) (int, error) {
	return 0, ErrDown
}
func (None) Transcribe(context.Context, []byte) (string, error) { return "", ErrDown }
func (None) TranscribeLive(context.Context, int, func(string, time.Duration)) Live {
	return noLive{}
}

// noLive is the transcription of None: it has no text.
type noLive struct{}

func (noLive) Write([]byte)                           {}
func (noLive) Finish(context.Context) (string, error) { return "", ErrDown }
func (noLive) Abort()                                 {}

// maxBuffered is the longest recording a buffered live transcription keeps:
// 60 s at 48 kHz.
const maxBuffered = 60 * 48000 * 2

// bufferedLive is a live transcription on a service that has none: the PCM
// is kept, and transcribed whole by Finish. It gives no partial text.
type bufferedLive struct {
	g    *httpService
	rate int

	mu     sync.Mutex
	pcm    []byte
	failed bool // too long, or written to after Finish or Abort
	closed bool
}

func (l *bufferedLive) Write(pcm []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || len(l.pcm)+len(pcm) > maxBuffered {
		l.failed, l.pcm = true, nil
		return
	}
	if !l.failed {
		l.pcm = append(l.pcm, pcm...)
	}
}

func (l *bufferedLive) Finish(ctx context.Context) (string, error) {
	l.mu.Lock()
	pcm, failed, closed := l.pcm, l.failed, l.closed
	l.closed, l.pcm = true, nil
	l.mu.Unlock()
	if failed || closed {
		return "", errors.New("voice service: live audio dropped")
	}
	return l.g.Transcribe(ctx, PCMWAV(pcm, l.rate))
}

func (l *bufferedLive) Abort() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed, l.pcm = true, nil
}

// liveRun is a live transcription on gladyss: the PCM goes up in one
// full duplex request, and the partial texts come back on its response.
type liveRun struct {
	g       *httpService
	wait    time.Duration // how long Finish waits for more text
	heard   chan struct{} // some text or silence came
	partial func(text string, silence time.Duration)
	queue   chan []byte        // PCM waiting to be written to the request body
	pr      *io.PipeReader     // the request body
	pw      *io.PipeWriter     // the other end of pr, fed by write
	cancel  context.CancelFunc // ends the request

	mu      sync.Mutex
	closed  bool // the queue is closed: Finish or Abort ran
	aborted bool // Abort ran: no partial is called any more
	failed  bool // audio was dropped, the text is not usable

	done chan struct{} // closed once text and err are set
	text string
	err  error
}

// TranscribeLive starts a transcription of the PCM written to it at rate. It
// returns at once. On gladyss, partial is called with the text so far as the
// service sends it, and the silence after it; another service transcribes the whole recording once it
// ends, and partial is not called.
func (g *httpService) TranscribeLive(ctx context.Context, rate int, partial func(text string, silence time.Duration)) Live {
	if g.cfg.Provider != Gladyss {
		return &bufferedLive{g: g, rate: rate}
	}
	ctx, cancel := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	l := &liveRun{
		g:       g,
		wait:    g.finalWait,
		heard:   make(chan struct{}, 1),
		partial: partial,
		queue:   make(chan []byte, liveQueueSize),
		pr:      pr,
		pw:      pw,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	go l.write()
	go l.read(ctx, rate)
	return l
}

// Write queues a copy of pcm for the request body. A transcription that falls
// behind, or is written to after Finish or Abort, is marked failed.
func (l *liveRun) Write(pcm []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.failed {
		l.failed = true
		return
	}
	select {
	case l.queue <- append([]byte(nil), pcm...):
	default:
		// The service reads slower than the phone sends: stop the request
		// now rather than upload audio that will not be used.
		l.failed = true
		l.cancel()
	}
}

// Finish ends the audio and waits for the final text. The request is always
// cancelled before it returns.
func (l *liveRun) Finish(ctx context.Context) (string, error) {
	defer l.cancel()
	l.closeQueue()
	timer := time.NewTimer(l.wait)
	defer timer.Stop()
	for waiting := true; waiting; {
		select {
		case <-l.done:
			waiting = false
		case <-l.heard:
			timer.Reset(l.wait) // behind the voice, and still catching up
		case <-ctx.Done():
			return "", fmt.Errorf("voice service: %w", ctx.Err())
		case <-timer.C:
			return "", fmt.Errorf("voice service: no more text after %v", l.wait)
		}
	}
	l.mu.Lock()
	failed := l.failed
	l.mu.Unlock()
	if failed {
		return "", errors.New("voice service: live audio dropped")
	}
	if l.err != nil {
		return "", l.err
	}
	return l.text, nil
}

// Abort drops the transcription: the request is cancelled and no partial is
// called after it returns. It is safe to call more than once, and after Finish.
func (l *liveRun) Abort() {
	l.mu.Lock()
	l.aborted = true
	l.mu.Unlock()
	l.cancel()
	l.closeQueue()
	l.pw.CloseWithError(context.Canceled)
}

// closeQueue ends the queue, which ends the request body once write has
// drained it. It does nothing if the queue is already closed.
func (l *liveRun) closeQueue() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.closed = true
		close(l.queue)
	}
}

// write copies the queued PCM into the request body, then ends the body.
func (l *liveRun) write() {
	for pcm := range l.queue {
		if _, err := l.pw.Write(pcm); err != nil {
			break // the request is over
		}
	}
	l.pw.Close()
}

// read runs the request and stores its result in text and err, then closes done.
func (l *liveRun) read(ctx context.Context, rate int) {
	defer close(l.done)
	defer l.pr.Close() // a request that ended must not leave write blocked
	l.text, l.err = l.stream(ctx, rate)
}

// stream does the request and reads its NDJSON response until the final line.
func (l *liveRun) stream(ctx context.Context, rate int) (string, error) {
	path := "/v1/audio/transcriptions/stream?rate=" + strconv.Itoa(rate) + "&model=" + url.QueryEscape(l.g.voice().STTModel)
	req, err := l.g.newRequest(ctx, path, l.pr, "application/octet-stream")
	if err != nil {
		return "", err
	}
	resp, err := l.g.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDown, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return "", statusError(resp)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), maxJSON)
	var acc strings.Builder
	for sc.Scan() {
		var line struct {
			Text    *string `json:"text"`
			Silence float64 `json:"silence"` // seconds heard since the last word
			Final   *string `json:"final"`
			Error   *string `json:"error"`
		}
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			return "", fmt.Errorf("voice service: bad transcription line: %w", err)
		}
		if line.Error != nil {
			return "", fmt.Errorf("voice service: %s", *line.Error)
		}
		if line.Text != nil || line.Silence > 0 {
			if line.Text != nil {
				acc.WriteString(*line.Text)
			}
			select {
			case l.heard <- struct{}{}:
			default:
			}
			l.emit(acc.String(), time.Duration(line.Silence*float64(time.Second)))
		}
		if line.Final != nil {
			return *line.Final, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("voice service: %w", err)
	}
	return "", errors.New("voice service: live transcription ended without a final text")
}

// emit calls partial with the text so far, unless the transcription is aborted.
func (l *liveRun) emit(acc string, silence time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.aborted {
		l.partial(strings.TrimSpace(acc), silence)
	}
}

// Warmer is a Service that can load its models before they are needed, so
// that the first words are not slow.
type Warmer interface {
	Warm(ctx context.Context)
}

// warmWAV is a tenth of a second of silence.
var warmWAV = PCMWAV(make([]byte, 24000/10*2), 24000)

// Warm has gladyss load its transcription model, by transcribing silence.
// Another service is not asked: each request may cost.
func (g *httpService) Warm(ctx context.Context) {
	if g.cfg.Provider == Gladyss {
		_, _ = g.Transcribe(ctx, warmWAV)
	}
}
