package voice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGladyssSpeak(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/speech" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("body: %v", err)
		}
		if body["input"] != "Bonjour." || body["response_format"] != "pcm" || body["stream"] != true {
			t.Errorf("body = %v", body)
		}
		w.Header().Set("Content-Type", "audio/pcm; rate=24000; channels=1; bits=16")
		w.Write(make([]byte, 30000))
	}))
	defer srv.Close()

	var calls, total int
	rate, err := newHTTP(Config{URL: srv.URL}, srv.Client()).Speak(context.Background(), "Bonjour.", func(pcm []byte, rate int) error {
		calls++
		total += len(pcm)
		if rate != 24000 {
			t.Errorf("chunk rate %d", rate)
		}
		if len(pcm) > 9600 {
			t.Errorf("chunk of %d bytes", len(pcm))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls < 4 || total != 30000 || rate != 24000 {
		t.Fatalf("calls %d, total %d, rate %d", calls, total, rate)
	}
}

func TestGladyssSpeakRateHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Sample-Rate", "22050")
		w.Write(make([]byte, 100))
	}))
	defer srv.Close()
	rate, err := newHTTP(Config{URL: srv.URL}, srv.Client()).Speak(context.Background(), "x", func([]byte, int) error { return nil })
	if err != nil || rate != 22050 {
		t.Fatalf("rate %d, err %v", rate, err)
	}
}

func TestGladyssTranscribe(t *testing.T) {
	wav := []byte("RIFF....WAVEfmt fake")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" {
			t.Errorf("path %s", r.URL.Path)
		}
		f, h, err := r.FormFile("file")
		if err != nil {
			t.Errorf("file: %v", err)
			http.Error(w, "no file", 400)
			return
		}
		got, _ := io.ReadAll(f)
		if string(got) != string(wav) || h.Filename != "voice.wav" {
			t.Errorf("file %q named %q", got, h.Filename)
		}
		if r.FormValue("model") != "kyutai" {
			t.Errorf("model %q", r.FormValue("model"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"text":"bonjour"}`))
	}))
	defer srv.Close()
	text, err := newHTTP(Config{URL: srv.URL}, srv.Client()).Transcribe(context.Background(), wav)
	if err != nil || text != "bonjour" {
		t.Fatalf("text %q, err %v", text, err)
	}
}

// closedURL is the address of a port nobody listens on.
func closedURL(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return "http://" + addr
}

func TestGladyssDown(t *testing.T) {
	g := newHTTP(Config{URL: closedURL(t)}, http.DefaultClient)
	if _, err := g.Speak(context.Background(), "x", func([]byte, int) error { return nil }); !errors.Is(err, ErrDown) {
		t.Fatalf("Speak err = %v", err)
	}
	if _, err := g.Transcribe(context.Background(), []byte("x")); !errors.Is(err, ErrDown) {
		t.Fatalf("Transcribe err = %v", err)
	}
}

func TestGladyssHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"error":"speech to text not configured"}`))
	}))
	defer srv.Close()
	g := newHTTP(Config{URL: srv.URL}, srv.Client())
	if _, err := g.Transcribe(context.Background(), []byte("x")); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("Transcribe err = %v", err)
	}
	if _, err := g.Speak(context.Background(), "x", func([]byte, int) error { return nil }); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("Speak err = %v", err)
	}
}

func TestGladyssChunkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, 30000))
	}))
	defer srv.Close()
	stop := errors.New("stop")
	calls := 0
	_, err := newHTTP(Config{URL: srv.URL}, srv.Client()).Speak(context.Background(), "x", func([]byte, int) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
}

func TestGladyssBaseSlash(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Write([]byte(`{"text":"ok"}`))
	}))
	defer srv.Close()
	if text, err := newHTTP(Config{URL: srv.URL + "/"}, srv.Client()).Transcribe(context.Background(), []byte("x")); err != nil || text != "ok" {
		t.Fatalf("text %q, err %v", text, err)
	}
}

// A voice service that stops answering, before its headers or mid-speech,
// gives up after the stall time instead of holding the queue.
func TestGladyssStall(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"mid"`) {
			w.Write(make([]byte, 9600))
			w.(http.Flusher).Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	for _, text := range []string{"x", "mid"} {
		g := newHTTP(Config{URL: srv.URL}, srv.Client())
		g.stall = 100 * time.Millisecond
		start := time.Now()
		_, err := g.Speak(context.Background(), text, func([]byte, int) error { return nil })
		if !errors.Is(err, ErrDown) || time.Since(start) > 2*time.Second {
			t.Fatalf("%s: err %v after %v", text, err, time.Since(start))
		}
	}
}

// Each provider gets the fields it expects: gladyss streams and keeps its
// own defaults, an OpenAI service gets a model and a voice, the API key and
// the options go to both.
func TestSpeechRequest(t *testing.T) {
	for _, tc := range []struct {
		cfg  Config
		want map[string]any
		auth string
	}{
		{Config{}, map[string]any{"stream": true}, ""},
		{Config{Voice: "nova", Options: map[string]any{"engine": "qwen", "autotune": true}},
			map[string]any{"stream": true, "voice": "nova", "engine": "qwen", "autotune": true}, ""},
		{Config{Provider: OpenAI, APIKey: "k"},
			map[string]any{"model": "gpt-4o-mini-tts", "voice": "alloy"}, "Bearer k"},
		{Config{Provider: OpenAI, Model: "tts-1", Voice: "echo", Options: map[string]any{"speed": 1.5}},
			map[string]any{"model": "tts-1", "voice": "echo", "speed": 1.5}, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["input"] != "x" || body["response_format"] != "pcm" {
				t.Errorf("%+v: body %v", tc.cfg, body)
			}
			delete(body, "input")
			delete(body, "response_format")
			if !maps.Equal(body, tc.want) {
				t.Errorf("%+v: body %v, want %v", tc.cfg, body, tc.want)
			}
			if got := r.Header.Get("Authorization"); got != tc.auth {
				t.Errorf("%+v: Authorization %q", tc.cfg, got)
			}
			w.Write(make([]byte, 100))
		}))
		tc.cfg.URL = srv.URL
		if _, err := newHTTP(tc.cfg, srv.Client()).Speak(context.Background(), "x", func([]byte, int) error { return nil }); err != nil {
			t.Error(err)
		}
		srv.Close()
	}
}

// Options cannot replace the text or the format.
func TestSpeechOptionsKeepInput(t *testing.T) {
	g := newHTTP(Config{URL: "http://x", Options: map[string]any{"input": "no", "response_format": "mp3"}}, nil)
	b, _ := g.speechBody("yes")
	var body map[string]any
	json.Unmarshal(b, &body)
	if body["input"] != "yes" || body["response_format"] != "pcm" {
		t.Fatal(body)
	}
}

// A service without live transcription gets the whole recording as a WAV
// once it ends, with the provider's model.
func TestBufferedLive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" || r.FormValue("model") != "whisper-1" {
			t.Errorf("%s model %q", r.URL.Path, r.FormValue("model"))
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		wav, _ := io.ReadAll(f)
		if len(wav) != 44+8 {
			t.Errorf("WAV of %d bytes", len(wav))
		}
		w.Write([]byte(`{"text":"bonjour"}`))
	}))
	defer srv.Close()
	l := newHTTP(Config{URL: srv.URL, Provider: OpenAI}, srv.Client()).TranscribeLive(context.Background(), 24000, func(string, time.Duration) { t.Error("partial") })
	l.Write(make([]byte, 4))
	l.Write(make([]byte, 4))
	if text, err := l.Finish(context.Background()); err != nil || text != "bonjour" {
		t.Fatal(text, err)
	}
}

func TestNewProvider(t *testing.T) {
	if s, err := New(Config{}); err != nil || s != (None{}) {
		t.Fatal(s, err)
	}
	if _, err := New(Config{URL: "http://x", Provider: "nope"}); err == nil {
		t.Fatal("unknown provider accepted")
	}
}
