package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	defaultVoiceRate = 24000 // sample rate assumed when the service does not send one
	voiceChunkSize   = 9600  // bytes of PCM handed to the callback at once (even: 16-bit samples)
	maxVoiceJSON     = 1 << 20
	maxVoiceErrText  = 200 // bytes of a non-JSON error body quoted in the error

	// voiceStall is how long speech may give nothing (its headers, then each
	// piece) before the sentence is given up: a service that hangs must not
	// hold the queue, announcements included. It covers loading the model.
	voiceStall = 15 * time.Second
)

// errVoiceDown reports that the voice service cannot be reached at all.
var errVoiceDown = errors.New("voice service unreachable")

// voiceService is the speech side of the voice mode: text to speech and
// speech to text.
type voiceService interface {
	// Speak synthesizes text and calls chunk with the raw 16-bit PCM, and its
	// sample rate, as it arrives. It returns that sample rate.
	Speak(ctx context.Context, text string, chunk func(pcm []byte, rate int) error) (rate int, err error)
	// Transcribe returns the text of a WAV recording.
	Transcribe(ctx context.Context, wav []byte) (string, error)
	// TranscribeLive starts a transcription of PCM at rate, fed while the
	// user speaks. partial gets the text so far as it comes.
	TranscribeLive(ctx context.Context, rate int, partial func(text string)) liveTranscription
}

// gladyss is a voiceService backed by the local gladyss HTTP service, which
// speaks the OpenAI audio routes.
type gladyss struct {
	base      string
	client    *http.Client
	stall     time.Duration // a request that gets nothing for that long gives up
	finalWait time.Duration // how long a live transcription waits for its final text
}

// newGladyss returns a voiceService for the gladyss service at base, using
// client for the requests. A trailing slash on base is ignored.
func newGladyss(base string, client *http.Client) voiceService {
	return &gladyss{base: strings.TrimSuffix(base, "/"), client: client, stall: voiceStall, finalWait: liveFinalWait}
}

// Speak streams the synthesized speech for text to chunk, in pieces of at
// most voiceChunkSize bytes. The rate comes from the X-Sample-Rate header.
// Errors returned by chunk stop the stream and are returned as they are.
func (g *gladyss) Speak(ctx context.Context, text string, chunk func(pcm []byte, rate int) error) (int, error) {
	body, err := json.Marshal(map[string]any{
		"input":           text,
		"response_format": "pcm",
		"stream":          true,
	})
	if err != nil {
		return 0, err
	}
	// The watchdog cancels the request when nothing comes for g.stall; it
	// is paused while chunk runs (a slow phone is not a stalled service).
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stalled atomic.Bool
	watchdog := time.AfterFunc(g.stall, func() { stalled.Store(true); cancel() })
	defer watchdog.Stop()
	fail := func(err error) error {
		if stalled.Load() {
			return fmt.Errorf("%w: no answer for %v", errVoiceDown, g.stall)
		}
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+"/v1/audio/speech", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, fail(fmt.Errorf("%w: %v", errVoiceDown, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return 0, voiceStatusError(resp)
	}

	rate, err := strconv.Atoi(resp.Header.Get("X-Sample-Rate"))
	if err != nil || rate <= 0 {
		rate = defaultVoiceRate
	}

	// Every piece but the last is a whole number of voiceChunkSize bytes,
	// so no sample is ever split between two calls.
	buf := make([]byte, voiceChunkSize)
	var pending []byte
	for {
		watchdog.Reset(g.stall)
		n, rerr := resp.Body.Read(buf)
		pending = append(pending, buf[:n]...)
		for len(pending) >= voiceChunkSize {
			watchdog.Stop()
			if err := chunk(pending[:voiceChunkSize], rate); err != nil {
				return rate, err
			}
			pending = pending[voiceChunkSize:]
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rate, fail(rerr)
		}
	}
	if len(pending) > 0 {
		if err := chunk(pending, rate); err != nil {
			return rate, err
		}
	}
	return rate, nil
}

// Transcribe posts the WAV recording to the transcription route and returns
// the recognized text.
func (g *gladyss) Transcribe(ctx context.Context, wav []byte) (string, error) {
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	fw, err := mw.CreateFormFile("file", "voice.wav")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(wav); err != nil {
		return "", err
	}
	if err := mw.WriteField("model", "stt"); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+"/v1/audio/transcriptions", &form)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := g.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errVoiceDown, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return "", voiceStatusError(resp)
	}

	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxVoiceJSON)).Decode(&out); err != nil {
		return "", fmt.Errorf("voice service: bad transcription response: %w", err)
	}
	return out.Text, nil
}

// voiceStatusError builds the error for a response with a failing status. It
// quotes the "error" field of a JSON body, or else the start of the raw body.
func voiceStatusError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxVoiceJSON))
	msg := strings.TrimSpace(string(raw))
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &payload) == nil && payload.Error != "" {
		msg = payload.Error
	} else if len(msg) > maxVoiceErrText {
		msg = msg[:maxVoiceErrText]
	}
	return fmt.Errorf("voice service: %d %s", resp.StatusCode, msg)
}
