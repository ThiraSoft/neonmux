package remote

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
)

func job(path string, m MediaMsg) mediaJob {
	return mediaJob{m, agentchat.File{Path: path, Type: "image/png"}, true}
}

// fetch puts a file together as the phone does.
func fetch(t *testing.T, path string, preview bool) ([]byte, MediaChunkMsg) {
	t.Helper()
	var got []byte
	for {
		c := job(path, MediaMsg{Offset: int64(len(got)), Preview: preview}).answer(&embedCache{})
		if c.Error != "" {
			t.Fatal(c.Error)
		}
		got = append(got, c.Data...)
		if int64(len(got)) >= c.Size {
			return got, c
		}
	}
}

func TestMediaChunks(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, mediaChunk, mediaChunk*2 + 5} {
		data := make([]byte, n)
		rand.New(rand.NewSource(1)).Read(data)
		p := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, _ := fetch(t, p, false); !bytes.Equal(got, data) {
			t.Errorf("%d bytes: another content", n)
		}
	}
}

func TestMediaErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	small, fifo, big := filepath.Join(dir, "s"), filepath.Join(dir, "p"), filepath.Join(dir, "b")
	if err := os.WriteFile(small, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, mediaMax+1); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		j    mediaJob
		want string
	}{
		{"deleted", job(dir+"/gone", MediaMsg{}), "gone"},
		{"a directory", job(dir, MediaMsg{}), "gone"},
		{"a pipe", job(fifo, MediaMsg{}), "gone"},
		{"past the end", job(small, MediaMsg{Offset: 4}), "failed"},
		{"before the start", job(small, MediaMsg{Offset: -1}), "failed"},
		{"too big", job(big, MediaMsg{}), "too big"},
		{"never shown", mediaJob{}, "not shown"},
	} {
		if got := tc.j.answer(&embedCache{}).Error; got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMediaVersion(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "f")
	write := func(s string, at time.Time) string {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return job(p, MediaMsg{}).answer(&embedCache{}).Ver
	}
	at := time.Now()
	if a, b := write("one", at), write("two", at.Add(time.Second)); a == b {
		t.Error("a rewritten file keeps its version")
	}
}

func TestMediaPreview(t *testing.T) {
	t.Parallel()
	m := image.NewNRGBA(image.Rect(0, 0, 2000, 1000))
	rand.New(rand.NewSource(1)).Read(m.Pix)
	for i := 3; i < len(m.Pix); i += 4 {
		m.Pix[i] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "big.png")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	got, c := fetch(t, p, true)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got))
	if err != nil || len(got) > maxImagePayload || cfg.Width > maxImageSide || c.Type != "image/jpeg" {
		t.Errorf("%d bytes, %d wide, %s, %v", len(got), cfg.Width, c.Type, err)
	}
	if full, _ := fetch(t, p, false); !bytes.Equal(full, buf.Bytes()) {
		t.Error("the file itself was changed")
	}
}

// Over a connection: only the files of the chat shown are served.
func TestMediaOverConn(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(p, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newChatFixture(t)
	f.write("projects/-x/S1.jsonl", []byte(assistantLine("a1", "[a]("+p+")")))
	_, client := startChatConn(t, f)
	ask := func(m MediaMsg) MediaChunkMsg {
		client.writeMsg(t, wMedia, m)
		var c MediaChunkMsg
		if err := json.Unmarshal(readUntil(t, client, wMediaChunk, wError), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := ask(MediaMsg{Req: 1, Entry: "a1"}); c.Error != "not shown" {
		t.Errorf("before the chat was read: %+v", c)
	}
	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	if m := readChat(t, client); m.Entries[0].Media.Files[0].Path != "" {
		t.Error("the path reached the phone")
	}
	if c := ask(MediaMsg{Req: 2, Entry: "a1"}); c.Req != 2 || string(c.Data) != "content" || c.Type != "image/png" {
		t.Errorf("%+v", c)
	}
	if c := ask(MediaMsg{Req: 3, Entry: "a1", File: 1}); c.Error != "not shown" {
		t.Errorf("a file that is not there: %+v", c)
	}
}

// An image an agent looked at comes from its transcript, which grows
// meanwhile; its file may be gone.
func TestMediaSeenOverConn(t *testing.T) {
	t.Parallel()
	data := make([]byte, mediaChunk+100)
	rand.New(rand.NewSource(1)).Read(data)
	line, err := json.Marshal(map[string]any{"type": "user", "uuid": "r1", "toolUseResult": map[string]any{"type": "image"},
		"message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": data}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	f := newChatFixture(t)
	f.write("projects/-x/S1.jsonl", []byte(assistantLine("a1", "I look")+string(line)+"\n"))
	_, client := startChatConn(t, f)
	client.writeMsg(t, wReading, ReadingMsg{Pane: "k1", On: true})
	m := readChat(t, client)
	if len(m.Entries) != 2 || m.Entries[1].Role != "seen" || m.Entries[1].Media.Files[0].Size != int64(len(data)) {
		t.Fatalf("%+v", m.Entries)
	}
	var got []byte
	ver := ""
	for len(got) < len(data) {
		client.writeMsg(t, wMedia, MediaMsg{Req: 1, Entry: "r1", Offset: int64(len(got))})
		var c MediaChunkMsg
		if err := json.Unmarshal(readUntil(t, client, wMediaChunk, wError), &c); err != nil {
			t.Fatal(err)
		}
		if c.Error != "" || len(c.Data) == 0 || (ver != "" && c.Ver != ver) {
			t.Fatalf("%q, version %q then %q", c.Error, ver, c.Ver)
		}
		ver = c.Ver
		got = append(got, c.Data...)
		f.append("S1", assistantLine("more", "still at it"))
	}
	if !bytes.Equal(got, data) {
		t.Error("another content")
	}
}
