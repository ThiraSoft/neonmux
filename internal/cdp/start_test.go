package cdp

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// TestFakeBrowser is not a test: run by the test binary itself as a browser
// (NMX_FAKE_BROWSER set), it answers each call on the debugging pipe, the
// first one only after NMX_FAKE_BROWSER (a duration): a slow start.
func TestFakeBrowser(t *testing.T) {
	delay, err := time.ParseDuration(os.Getenv("NMX_FAKE_BROWSER"))
	if err != nil {
		t.Skip("run as a fake browser by TestSlowStart")
	}
	in, out := os.NewFile(3, "in"), os.NewFile(4, "out")
	br := bufio.NewReader(in)
	for first := true; ; first = false {
		data, err := br.ReadBytes(0)
		if err != nil {
			os.Exit(0)
		}
		var m struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(data[:len(data)-1], &m)
		if first {
			time.Sleep(delay)
		}
		_, _ = out.Write(append([]byte(`{"id":`+jsonInt(m.ID)+`,"result":{}}`), 0))
	}
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }

// A browser slow to start (the CI runner's took longer than a call may
// wait) still gets its first call answered: the first answer may take
// startTimeout, the later ones callTimeout.
func TestSlowStart(t *testing.T) {
	defer func(c, s time.Duration) { callTimeout, startTimeout = c, s }(callTimeout, startTimeout)
	callTimeout, startTimeout = 200*time.Millisecond, 5*time.Second
	t.Setenv("NMX_FAKE_BROWSER", "600ms")
	b, err := Launch([]string{os.Args[0], "-test.run=^TestFakeBrowser$", "--"}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Call("Browser.getVersion", nil, nil); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if err := b.Call("Browser.getVersion", nil, nil); err != nil {
		t.Fatalf("second call: %v", err)
	}
}
