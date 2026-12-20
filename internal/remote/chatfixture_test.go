package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
)

// chatFixture is a Claude config directory of one process, as the tests lay
// it out: sessions/4242.json and projects/-x/S1.jsonl.
type chatFixture struct {
	t    *testing.T
	home string
}

func newChatFixture(t *testing.T) *chatFixture {
	t.Helper()
	f := &chatFixture{t: t, home: t.TempDir()}
	for _, dir := range []string{"sessions", "projects/-x"} {
		if err := os.MkdirAll(filepath.Join(f.home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.writeSession("S1")
	f.copyTranscript("S1", "basic.jsonl")
	return f
}

// writeSession points the process at sessionId.
func (f *chatFixture) writeSession(sessionID string) {
	f.t.Helper()
	data, err := json.Marshal(map[string]any{"pid": 4242, "sessionId": sessionID, "cwd": "/x"})
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(filepath.Join("sessions", "4242.json"), data)
}

// copyTranscript starts projects/-x/<name>.jsonl with a testdata file.
func (f *chatFixture) copyTranscript(name, fixture string) {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "chat", fixture))
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(filepath.Join("projects", "-x", name+".jsonl"), data)
}

// append adds s at the end of a transcript, as Claude Code does.
func (f *chatFixture) append(name, s string) {
	f.t.Helper()
	p := filepath.Join(f.home, "projects", "-x", name+".jsonl")
	data, err := os.ReadFile(p)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, append(data, s...), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// write puts data at a path under home.
func (f *chatFixture) write(rel string, data []byte) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.home, rel), data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// userLine is a user message of uuid saying text.
func userLine(uuid, text string) string {
	b, err := json.Marshal(map[string]any{
		"type": "user", "uuid": uuid, "isSidechain": false,
		"message": map[string]any{"role": "user", "content": text},
	})
	if err != nil {
		panic(err)
	}
	return string(b) + "\n"
}

// assistantLine is an assistant message of uuid whose one text block says text.
func assistantLine(uuid, text string) string {
	b, err := json.Marshal(map[string]any{
		"type": "assistant", "uuid": uuid, "isSidechain": false,
		"message": map[string]any{"id": "m_" + uuid, "role": "assistant",
			"content": []map[string]string{{"type": "text", "text": text}}},
	})
	if err != nil {
		panic(err)
	}
	return string(b) + "\n"
}

// entriesOf reads the entries of a reader, failing the test on an error.
func entriesOf(t *testing.T, c agentchat.Source) ([]agentchat.Entry, bool) {
	t.Helper()
	list, changed, err := c.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	return list, changed
}
