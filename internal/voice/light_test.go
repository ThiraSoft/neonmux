package voice

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// The light voice replaces the usual one from the next sentence on, for every
// service on the same file, and gladyss is asked for the card until it is
// done speaking.
func TestLightVoice(t *testing.T) {
	asked := make(chan string, 8)
	busy := map[string]bool{"/engines/qwen/unload": true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if busy[r.URL.Path] {
			busy[r.URL.Path] = false
			w.WriteHeader(http.StatusConflict)
		}
		asked <- r.Method + " " + r.URL.Path
	}))
	defer srv.Close()
	cfg := Config{
		URL: srv.URL, Model: "m", Voice: "nova", Options: map[string]any{"engine": "qwen"},
		Light: map[string]any{"engine": "pocket", "voice": "gladyss"}, LightFile: filepath.Join(t.TempDir(), "state", "voice-light"),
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
	if err := daemon.SetLight(true); err != nil {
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
		if err := daemon.SetLight(false); err != nil {
			t.Fatal(err)
		}
	}
	body(map[string]any{"model": "m", "voice": "nova", "engine": "qwen"})

	none := newHTTP(Config{URL: srv.URL}, srv.Client())
	if none.HasLight() || none.Light() || none.SetLight(true) == nil {
		t.Fatal("a light voice without settings")
	}
}

// The transcription model follows the voice, live and whole, and the one just
// chosen is loaded at once.
func TestLightSTTModel(t *testing.T) {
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
		URL: srv.URL, STTModel: "card", LightSTTModel: "cpu",
		Light: map[string]any{"engine": "pocket"}, LightFile: filepath.Join(t.TempDir(), "voice-light"),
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
	g.SetLight(true)
	next("whole cpu")
	live()
	next("live cpu")
	g.SetLight(false)
	next("whole card")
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
