package voice

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func (s *fakeSpeech) TranscribeLive(ctx context.Context, rate int, partial func(string, time.Duration)) Live {
	return None{}.TranscribeLive(ctx, rate, partial)
}

func TestPCMWAV(t *testing.T) {
	w := PCMWAV([]byte{1, 2, 3, 4}, 24000)
	if len(w) != 48 || string(w[0:4]) != "RIFF" || string(w[8:12]) != "WAVE" || string(w[36:40]) != "data" {
		t.Fatalf("header %q", w)
	}
	if binary.LittleEndian.Uint32(w[24:]) != 24000 || binary.LittleEndian.Uint32(w[40:]) != 4 ||
		binary.LittleEndian.Uint16(w[22:]) != 1 || binary.LittleEndian.Uint16(w[34:]) != 16 {
		t.Fatalf("fields %v", w[20:44])
	}
	if string(w[44:]) != "\x01\x02\x03\x04" {
		t.Fatalf("data %v", w[44:])
	}
}

// liveServer is a full duplex stand-in for gladyss's streaming route: each
// piece of body it reads comes back at once as a text line with that piece
// as its text, and the end of the body gives the final line.
func liveServer(t *testing.T, got *[]byte, mu *sync.Mutex) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions/stream" || r.URL.Query().Get("rate") != "24000" {
			t.Errorf("url %s", r.URL)
		}
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		enc := json.NewEncoder(w)
		buf := make([]byte, 4096)
		var all []string
		for {
			n, err := r.Body.Read(buf)
			if n > 0 {
				mu.Lock()
				*got = append(*got, buf[:n]...)
				mu.Unlock()
				all = append(all, string(buf[:n]))
				enc.Encode(map[string]string{"text": " " + string(buf[:n])})
				w.(http.Flusher).Flush()
			}
			if err != nil {
				break
			}
		}
		enc.Encode(map[string]string{"final": strings.Join(all, " ") + " ."})
	}))
}

func TestGladyssLive(t *testing.T) {
	var got []byte
	var mu sync.Mutex
	srv := liveServer(t, &got, &mu)
	defer srv.Close()

	partials := make(chan string, 10)
	l := newHTTP(Config{URL: srv.URL}, srv.Client()).TranscribeLive(context.Background(), 24000, func(s string, _ time.Duration) { partials <- s })
	next := func() string {
		select {
		case p := <-partials:
			return p
		case <-time.After(2 * time.Second):
			t.Fatal("no partial")
			return ""
		}
	}
	// Each partial arrives before the next piece is even written: the
	// request is full duplex.
	l.Write([]byte("un"))
	if p := next(); p != "un" {
		t.Fatalf("partial %q", p)
	}
	l.Write([]byte("deux"))
	if p := next(); p != "un deux" {
		t.Fatalf("partial %q", p)
	}
	text, err := l.Finish(context.Background())
	if err != nil || text != "un deux ." {
		t.Fatalf("final %q, err %v", text, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if string(got) != "undeux" {
		t.Fatalf("server got %q", got)
	}
}

// The silence gladyss heard comes with the text before it.
func TestGladyssLiveSilence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"text":" un"}`+"\n"+`{"silence":1.28}`+"\n"+`{"final":"un"}`+"\n")
	}))
	defer srv.Close()
	type part struct {
		text    string
		silence time.Duration
	}
	var got []part
	l := newHTTP(Config{URL: srv.URL}, srv.Client()).TranscribeLive(context.Background(), 24000, func(s string, d time.Duration) { got = append(got, part{s, d}) })
	if text, err := l.Finish(context.Background()); err != nil || text != "un" {
		t.Fatalf("final %q, err %v", text, err)
	}
	if len(got) != 2 || got[0] != (part{"un", 0}) || got[1] != (part{"un", 1280 * time.Millisecond}) {
		t.Fatalf("partials %v", got)
	}
}

func TestGladyssLiveFallsBackOnStatus(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusConflict, http.StatusServiceUnavailable} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			w.Write([]byte(`{"error":"no"}`))
		}))
		l := newHTTP(Config{URL: srv.URL}, srv.Client()).TranscribeLive(context.Background(), 24000, func(string, time.Duration) { t.Error("partial on error") })
		l.Write([]byte("un"))
		if _, err := l.Finish(context.Background()); err == nil {
			t.Errorf("%d: Finish succeeded", code)
		}
		srv.Close()
	}
}

func TestGladyssLiveDown(t *testing.T) {
	l := newHTTP(Config{URL: closedURL(t)}, http.DefaultClient).TranscribeLive(context.Background(), 24000, func(string, time.Duration) {})
	l.Write([]byte("un"))
	if _, err := l.Finish(context.Background()); !errors.Is(err, ErrDown) {
		t.Fatalf("err %v, want ErrDown", err)
	}
}

func TestGladyssLiveNoFinal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Write([]byte(`{"text":"un"}` + "\n"))
	}))
	defer srv.Close()
	l := newHTTP(Config{URL: srv.URL}, srv.Client()).TranscribeLive(context.Background(), 24000, func(string, time.Duration) {})
	l.Write([]byte("un"))
	if _, err := l.Finish(context.Background()); err == nil {
		t.Fatal("Finish succeeded without a final line")
	}
}

func TestGladyssLiveErrorLine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Write([]byte(`{"error":"model failed to load"}` + "\n"))
	}))
	defer srv.Close()
	l := newHTTP(Config{URL: srv.URL}, srv.Client()).TranscribeLive(context.Background(), 24000, func(string, time.Duration) {})
	if _, err := l.Finish(context.Background()); err == nil || !strings.Contains(err.Error(), "failed to load") {
		t.Fatalf("err %v", err)
	}
}

// A service that never sends its final line does not hold the recording:
// Finish gives up after liveFinalWait.
func TestGladyssLiveFinalWait(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	g := newHTTP(Config{URL: srv.URL}, srv.Client())
	g.finalWait = 100 * time.Millisecond
	l := g.TranscribeLive(context.Background(), 24000, func(string, time.Duration) {})
	start := time.Now()
	if _, err := l.Finish(context.Background()); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

func TestGladyssLiveAbort(t *testing.T) {
	gone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).EnableFullDuplex()
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		sc := bufio.NewReader(r.Body)
		for {
			if _, err := sc.ReadByte(); err != nil {
				break
			}
			w.Write([]byte(`{"text":"x"}` + "\n"))
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
		close(gone)
	}))
	defer srv.Close()
	var mu sync.Mutex
	aborted, late := false, false
	first := make(chan struct{}, 1)
	l := newHTTP(Config{URL: srv.URL}, srv.Client()).TranscribeLive(context.Background(), 24000, func(string, time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		if aborted {
			late = true
		}
		select {
		case first <- struct{}{}:
		default:
		}
	})
	l.Write([]byte("a"))
	<-first
	l.Abort()
	mu.Lock()
	aborted = true
	mu.Unlock()
	l.Write([]byte("b"))
	select {
	case <-gone:
	case <-time.After(2 * time.Second):
		t.Fatal("the request outlived Abort")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if late {
		t.Fatal("partial called after Abort returned")
	}
}

// Write never blocks the connection loop, even when the service reads
// nothing.
func TestGladyssLiveWriteNeverBlocks(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	// The handler never reads the body, so it never sees the client go:
	// release it before Close waits for it.
	defer srv.Close()
	defer close(release)
	l := newHTTP(Config{URL: srv.URL}, srv.Client()).TranscribeLive(context.Background(), 24000, func(string, time.Duration) {})
	defer l.Abort()
	done := make(chan struct{})
	go func() {
		for range 1000 {
			l.Write(make([]byte, 12000))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Write blocked")
	}
}
