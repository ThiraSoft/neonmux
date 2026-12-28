package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	defaultRate    = 24000 // sample rate assumed when the service does not send one
	chunkSize      = 9600  // bytes of PCM handed to the callback at once (even: 16-bit samples)
	maxJSON        = 1 << 20
	maxErrText     = 200 // bytes of a non-JSON error body quoted in the error
	DefaultTimeout = 15 * time.Second
)

// ErrDown reports that the voice service cannot be reached at all.
var ErrDown = errors.New("voice service unreachable")

// Service is text to speech and speech to text. The audio is 16-bit signed
// little-endian mono PCM both ways.
type Service interface {
	// Speak synthesizes text and calls chunk with the PCM, and its sample
	// rate, as it arrives. It returns that sample rate. An error returned by
	// chunk stops the speech and is returned as it is.
	Speak(ctx context.Context, text string, chunk func(pcm []byte, rate int) error) (rate int, err error)
	// Transcribe returns the text of a WAV recording.
	Transcribe(ctx context.Context, wav []byte) (string, error)
	// TranscribeLive starts a transcription of PCM at rate, fed while the
	// user speaks. partial gets the text so far as it comes, when the
	// service gives any, and between words how much silence was heard since
	// the last: of sound, so a service that is late does not pass for it.
	TranscribeLive(ctx context.Context, rate int, partial func(text string, silence time.Duration)) Live
}

// The providers New knows.
const (
	// Gladyss is the gladyss service: the OpenAI audio routes, speech
	// streamed with the sample rate in X-Sample-Rate, and a full duplex
	// route for live transcription.
	Gladyss = "gladyss"
	// OpenAI is any service with OpenAI's /v1/audio/speech and
	// /v1/audio/transcriptions routes (OpenAI itself, or a local server
	// that copies them). Live transcription is done on the whole
	// recording once it ends.
	OpenAI = "openai"
)

// Config says which voice service to use and how to ask it.
type Config struct {
	Provider string // Gladyss (the default) or OpenAI
	URL      string // base URL, without /v1
	APIKey   string // sent as a bearer token, "" for none

	Model    string         // speech model, "" for the provider's default
	Voice    string         // "" for the provider's default
	STTModel string         // transcription model, "" for the provider's default
	Options  map[string]any // more fields of the speech request, as they are

	// Voices, when set, replaces Model, Voice, STTModel and Options by those
	// of the voice chosen. ChoiceFile holds its label; it is read at each
	// sentence, so the daemon and the window follow one choice. No file, or a
	// label that is gone: the first voice.
	Voices     []Voice
	ChoiceFile string
	// Transcriptions, when set, are the transcription models to choose from,
	// apart from the voice: they replace the voices' own. TranscriptionFile
	// works as ChoiceFile does.
	Transcriptions    []Transcription
	TranscriptionFile string

	// Timeout is how long speech may give nothing (its headers, then each
	// piece) before the sentence is given up: a service that hangs must
	// not hold the queue. It covers loading a model. 0: DefaultTimeout.
	Timeout time.Duration
}

// Voice is one of the voices to choose from: how it speaks, and what
// transcribes while it is in use.
type Voice struct {
	Label    string         `json:"label"`     // on the phone's button
	Model    string         `json:"model"`     // speech model, "" for the provider's default
	Name     string         `json:"name"`      // "" for the provider's default
	STTModel string         `json:"stt_model"` // "" for the provider's default
	Options  map[string]any `json:"options"`   // more fields of the speech request, as they are
}

// Transcription is one of the transcription models to choose from.
type Transcription struct {
	Label string `json:"label"` // on the phone's button
	Model string `json:"model"` // "" for the provider's default
}

// New returns the service cfg describes, None when it has no URL.
func New(cfg Config) (Service, error) {
	if cfg.URL == "" {
		return None{}, nil
	}
	switch cfg.Provider {
	case "", Gladyss, OpenAI:
	default:
		return nil, fmt.Errorf("voice provider %q unknown (%s or %s)", cfg.Provider, Gladyss, OpenAI)
	}
	// No client timeout: speech streams for as long as a sentence lasts;
	// each request has its own context.
	return newHTTP(cfg, &http.Client{}), nil
}

// httpService is a Service over HTTP, for both providers.
type httpService struct {
	base      string
	client    *http.Client
	cfg       Config
	stall     time.Duration // a request that gets nothing for that long gives up
	finalWait time.Duration // how long an ended live transcription waits for more text
}

// newHTTP returns the service of cfg using client for the requests, with
// the provider's defaults filled in. A trailing slash on the URL is ignored.
func newHTTP(cfg Config, client *http.Client) *httpService {
	if cfg.Provider == "" {
		cfg.Provider = Gladyss
	}
	if len(cfg.Voices) > 0 {
		// What is left there is only the provider's defaults.
		cfg.Model, cfg.Voice, cfg.STTModel, cfg.Options = "", "", "", nil
	}
	if cfg.Provider == OpenAI {
		cfg.Model = cmp(cfg.Model, "gpt-4o-mini-tts")
		cfg.Voice = cmp(cfg.Voice, "alloy")
		cfg.STTModel = cmp(cfg.STTModel, "whisper-1")
	} else {
		cfg.STTModel = cmp(cfg.STTModel, "kyutai")
	}
	stall := cfg.Timeout
	if stall <= 0 {
		stall = DefaultTimeout
	}
	return &httpService{base: strings.TrimSuffix(cfg.URL, "/"), client: client, cfg: cfg, stall: stall, finalWait: liveFinalWait}
}

// cmp returns s, or def when s is empty.
func cmp(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// speechBody is the JSON of a speech request for text.
func (g *httpService) speechBody(text string) ([]byte, error) {
	v := g.voice()
	req := maps.Clone(v.Options)
	if req == nil {
		req = map[string]any{}
	}
	req["input"] = text
	req["response_format"] = "pcm"
	if g.cfg.Provider == Gladyss {
		req["stream"] = true
	}
	if m := cmp(v.Model, g.cfg.Model); m != "" {
		req["model"] = m
	}
	if n := cmp(v.Name, g.cfg.Voice); n != "" {
		req["voice"] = n
	}
	return json.Marshal(req)
}

// newRequest is a POST to path on the service, with the API key if any.
func (g *httpService) newRequest(ctx context.Context, path string, body io.Reader, contentType string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	if g.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+g.cfg.APIKey)
	}
	return req, nil
}

// Speak streams the synthesized speech for text to chunk, in pieces of at
// most chunkSize bytes. The rate comes from the X-Sample-Rate header, else
// it is OpenAI's 24 kHz.
// Errors returned by chunk stop the stream and are returned as they are.
func (g *httpService) Speak(ctx context.Context, text string, chunk func(pcm []byte, rate int) error) (int, error) {
	body, err := g.speechBody(text)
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
			return fmt.Errorf("%w: no answer for %v", ErrDown, g.stall)
		}
		return err
	}

	req, err := g.newRequest(ctx, "/v1/audio/speech", bytes.NewReader(body), "application/json")
	if err != nil {
		return 0, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, fail(fmt.Errorf("%w: %v", ErrDown, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return 0, statusError(resp)
	}

	rate, err := strconv.Atoi(resp.Header.Get("X-Sample-Rate"))
	if err != nil || rate <= 0 {
		rate = defaultRate
	}

	// Every piece but the last is a whole number of chunkSize bytes,
	// so no sample is ever split between two calls.
	buf := make([]byte, chunkSize)
	var pending []byte
	for {
		watchdog.Reset(g.stall)
		n, rerr := resp.Body.Read(buf)
		pending = append(pending, buf[:n]...)
		for len(pending) >= chunkSize {
			watchdog.Stop()
			if err := chunk(pending[:chunkSize], rate); err != nil {
				return rate, err
			}
			pending = pending[chunkSize:]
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
func (g *httpService) Transcribe(ctx context.Context, wav []byte) (string, error) {
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	fw, err := mw.CreateFormFile("file", "voice.wav")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(wav); err != nil {
		return "", err
	}
	if err := mw.WriteField("model", g.voice().STTModel); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := g.newRequest(ctx, "/v1/audio/transcriptions", &form, mw.FormDataContentType())
	if err != nil {
		return "", err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDown, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return "", statusError(resp)
	}

	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSON)).Decode(&out); err != nil {
		return "", fmt.Errorf("voice service: bad transcription response: %w", err)
	}
	return out.Text, nil
}

// statusError builds the error for a response with a failing status. It
// quotes the "error" field of a JSON body, or else the start of the raw body.
func statusError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxJSON))
	msg := strings.TrimSpace(string(raw))
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &payload) == nil && payload.Error != "" {
		msg = payload.Error
	} else if len(msg) > maxErrText {
		msg = msg[:maxErrText]
	}
	return fmt.Errorf("voice service: %d %s", resp.StatusCode, msg)
}
