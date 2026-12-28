package voice

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The voice chosen replaces the other from the next sentence on, for every
// service on the same file, and gladyss is asked for the card until it is
// done speaking.
func TestChooseVoice(t *testing.T) {
	asked := make(chan string, 8)
	busy := map[string]bool{"/engines/qwen/unload": true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/engines/") {
			return // the transcription model, loaded ahead
		}
		if busy[r.URL.Path] {
			busy[r.URL.Path] = false
			w.WriteHeader(http.StatusConflict)
		}
		asked <- r.Method + " " + r.URL.Path
	}))
	defer srv.Close()
	cfg := Config{
		URL: srv.URL, ChoiceFile: filepath.Join(t.TempDir(), "state", "voice"),
		Voices: []Voice{
			{Label: "HD", Model: "m", Name: "nova", STTModel: "voxtral", Options: map[string]any{"engine": "qwen"}},
			{Label: "CPU", Options: map[string]any{"engine": "pocket", "voice": "gladyss"}},
			{Label: "Nix", Name: "nix", STTModel: "voxtral", Options: map[string]any{"engine": "qwen"}},
		},
	}
	daemon, window := newHTTP(cfg, srv.Client()), newHTTP(cfg, srv.Client())
	body := func(want map[string]any) {
		t.Helper()
		b, _ := window.speechBody("x")
		var got map[string]any
		json.Unmarshal(b, &got)
		want["input"], want["response_format"], want["stream"] = "x", "pcm", true
		if !maps.Equal(got, want) {
			t.Fatalf("body %v, want %v", got, want)
		}
	}
	body(map[string]any{"model": "m", "voice": "nova", "engine": "qwen"})
	if err := daemon.Choose("CPU"); err != nil {
		t.Fatal(err)
	}
	body(map[string]any{"voice": "gladyss", "engine": "pocket"})
	for _, want := range []string{"qwen", "voxtral", "qwen"} { // the busy one again, not the other
		select {
		case got := <-asked:
			if got != "POST /engines/"+want+"/unload" {
				t.Fatal(got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the card was not asked for")
		}
	}
	for range 2 { // twice: choosing the voice in use is not an error
		if err := daemon.Choose("Nix"); err != nil {
			t.Fatal(err)
		}
	}
	body(map[string]any{"voice": "nix", "engine": "qwen"})
	if got := window.Label(); got != "Nix" || !slices.Equal(window.Labels(), []string{"HD", "CPU", "Nix"}) {
		t.Fatalf("label %q of %q", got, window.Labels())
	}
	if daemon.Choose("Nova") == nil {
		t.Fatal("a voice that is not there")
	}
	// Taken out of the config: the first one.
	cfg.Voices = cfg.Voices[:2]
	if got := newHTTP(cfg, srv.Client()).Label(); got != "HD" {
		t.Fatal(got)
	}

	none := newHTTP(Config{URL: srv.URL}, srv.Client())
	if len(none.Labels()) != 0 || none.Label() != "" || none.Choose("HD") == nil {
		t.Fatal("a choice without settings")
	}
}

// The transcription model follows the voice, live and whole, and the one just
// chosen is loaded at once.
func TestChooseSTTModel(t *testing.T) {
	models := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/transcriptions":
			models <- "whole " + r.FormValue("model")
			w.Write([]byte(`{"text":""}`))
		case "/v1/audio/transcriptions/stream":
			io.Copy(io.Discard, r.Body)
			models <- "live " + r.URL.Query().Get("model")
			w.Write([]byte(`{"final":""}` + "\n"))
		}
	}))
	defer srv.Close()
	g := newHTTP(Config{
		URL: srv.URL, ChoiceFile: filepath.Join(t.TempDir(), "voice"),
		Voices: []Voice{{Label: "HD", STTModel: "card"}, {Label: "CPU", STTModel: "cpu"}},
	}, srv.Client())
	next := func(want string) {
		t.Helper()
		select {
		case got := <-models:
			if got != want {
				t.Fatalf("%q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("nothing asked, want %q", want)
		}
	}
	live := func() {
		t.Helper()
		if _, err := g.TranscribeLive(context.Background(), 24000, func(string, time.Duration) {}).Finish(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	live()
	next("live card")
	g.Choose("CPU")
	next("whole cpu")
	live()
	next("live cpu")
	g.Choose("HD")
	next("whole card")
}

// A list of transcriptions is chosen from apart from the voice, and takes the
// place of the voices' own models.
func TestChooseTranscription(t *testing.T) {
	asked := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/transcriptions" {
			asked <- r.FormValue("model")
			w.Write([]byte(`{"text":""}`))
			return
		}
		asked <- r.URL.Path
	}))
	defer srv.Close()
	dir := t.TempDir()
	g := newHTTP(Config{
		URL: srv.URL, ChoiceFile: filepath.Join(dir, "voice"), TranscriptionFile: filepath.Join(dir, "transcription"),
		Voices:         []Voice{{Label: "HD", STTModel: "kyutai", Options: map[string]any{"engine": "qwen"}}, {Label: "CPU"}},
		Transcriptions: []Transcription{{Label: "CPU", Model: "voxtral-cpu"}, {Label: "GPU", Model: "voxtral"}},
	}, srv.Client())
	next := func(want string) {
		t.Helper()
		select {
		case got := <-asked:
			if got != want {
				t.Fatalf("%q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("nothing asked, want %q", want)
		}
	}
	if g.Transcription() != "CPU" || g.voice().STTModel != "voxtral-cpu" {
		t.Fatal(g.voice())
	}
	if err := g.ChooseTranscription("GPU"); err != nil {
		t.Fatal(err)
	}
	next("voxtral") // loaded ahead, and the voice's engine stays on the card
	if err := g.Choose("CPU"); err != nil {
		t.Fatal(err)
	}
	next("/engines/qwen/unload") // not Voxtral, in use
	if g.Label() != "CPU" || g.Transcription() != "GPU" || g.voice().STTModel != "voxtral" {
		t.Fatal(g.voice(), g.Transcription())
	}
	if g.ChooseTranscription("TPU") == nil {
		t.Fatal("a transcription that is not there")
	}
}

// A transcription behind the voice is waited for as long as its text comes.
func TestFinishWaitsWhileTextComes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		for range 6 {
			w.Write([]byte(`{"text":"x"}` + "\n"))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
		w.Write([]byte(`{"final":"xxxxxx"}` + "\n"))
	}))
	defer srv.Close()
	g := newHTTP(Config{URL: srv.URL}, srv.Client())
	g.finalWait = 300 * time.Millisecond
	text, err := g.TranscribeLive(context.Background(), 24000, func(string, time.Duration) {}).Finish(context.Background())
	if err != nil || text != "xxxxxx" {
		t.Fatalf("%q, %v", text, err)
	}
}
