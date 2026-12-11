package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
	rate, err := newGladyss(srv.URL, srv.Client()).Speak(context.Background(), "Bonjour.", func(pcm []byte, rate int) error {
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
	rate, err := newGladyss(srv.URL, srv.Client()).Speak(context.Background(), "x", func([]byte, int) error { return nil })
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
		if r.FormValue("model") != "stt" {
			t.Errorf("model %q", r.FormValue("model"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"text":"bonjour"}`))
	}))
	defer srv.Close()
	text, err := newGladyss(srv.URL, srv.Client()).Transcribe(context.Background(), wav)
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
	g := newGladyss(closedURL(t), http.DefaultClient)
	if _, err := g.Speak(context.Background(), "x", func([]byte, int) error { return nil }); !errors.Is(err, errVoiceDown) {
		t.Fatalf("Speak err = %v", err)
	}
	if _, err := g.Transcribe(context.Background(), []byte("x")); !errors.Is(err, errVoiceDown) {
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
	g := newGladyss(srv.URL, srv.Client())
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
	_, err := newGladyss(srv.URL, srv.Client()).Speak(context.Background(), "x", func([]byte, int) error {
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
	if text, err := newGladyss(srv.URL+"/", srv.Client()).Transcribe(context.Background(), []byte("x")); err != nil || text != "ok" {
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
		g := newGladyss(srv.URL, srv.Client()).(*gladyss)
		g.stall = 100 * time.Millisecond
		start := time.Now()
		_, err := g.Speak(context.Background(), text, func([]byte, int) error { return nil })
		if !errors.Is(err, errVoiceDown) || time.Since(start) > 2*time.Second {
			t.Fatalf("%s: err %v after %v", text, err, time.Since(start))
		}
	}
}
