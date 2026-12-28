package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func jline(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

type obj = map[string]any

func toolCall(t *testing.T, uuid, id, name string) string {
	return jline(t, obj{"type": "assistant", "uuid": uuid, "message": obj{"content": []obj{{"type": "tool_use", "id": id, "name": name}}}})
}

func toolResult(t *testing.T, id string, sidechain bool, result any) string {
	return jline(t, obj{"type": "user", "uuid": "r" + id, "isSidechain": sidechain, "toolUseResult": result,
		"message": obj{"content": []obj{{"type": "tool_result", "tool_use_id": id, "content": "done"}}}})
}

func tempFile(t *testing.T, name, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The files Claude Code sent take the place of the tool's name.
func TestSentFiles(t *testing.T) {
	t.Parallel()
	png := tempFile(t, "a.png", "12345")
	result := obj{"caption": "Two files", "attachments": []obj{
		{"path": png, "size": 3, "media_type": "image/png", "image_width": 40, "image_height": 20},
		{"path": "/nonexistent/b.wav", "size": 9, "media_type": "audio/wav"},
		{"path": "relative.png"},
	}}
	f := newChatFixture(t)
	f.write("projects/-x/S1.jsonl", []byte(toolCall(t, "a", "t1", "SendUserFile")))
	c := newClaudeChat(f.home, 4242)
	if list, _ := entriesOf(t, c); len(list) != 1 || list[0].Role != "tool" {
		t.Fatalf("before the result: %+v", list)
	}
	f.append("S1", toolResult(t, "t1", false, result))
	list, changed := entriesOf(t, c)
	if !changed || len(list) != 1 || list[0].ID != "a" || list[0].Role != "media" || list[0].Text != "Two files" {
		t.Fatalf("after it: changed %v, %+v", changed, list)
	}
	files := list[0].Media.Files
	if len(files) != 2 ||
		files[0] != (File{Name: "a.png", Type: "image/png", Size: 5, W: 40, H: 20, Path: png}) ||
		files[1] != (File{Name: "b.wav", Type: "audio/wav", Size: 9, Gone: true, Path: "/nonexistent/b.wav"}) {
		t.Fatalf("files %+v", files)
	}
	if b, _ := json.Marshal(list); strings.Contains(string(b), filepath.Dir(png)) {
		t.Errorf("the path goes to the phone: %s", b)
	}
}

func TestNotSentFiles(t *testing.T) {
	t.Parallel()
	ok := obj{"attachments": []obj{{"path": tempFile(t, "a.png", "x")}}}
	for name, lines := range map[string]string{
		"another tool": toolCall(t, "a", "t1", "Bash") + toolResult(t, "t1", false, ok),
		"a failure":    toolCall(t, "a", "t1", "SendUserFile") + toolResult(t, "t1", false, "Error: no such file"),
		"no file":      toolCall(t, "a", "t1", "SendUserFile") + toolResult(t, "t1", false, obj{"attachments": []obj{}}),
		"a subagent":   toolCall(t, "a", "t1", "SendUserFile") + toolResult(t, "t1", true, ok),
	} {
		f := newChatFixture(t)
		f.write("projects/-x/S1.jsonl", []byte(lines))
		list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
		if len(list) != 1 || list[0].Role != "tool" || list[0].Media != nil {
			t.Errorf("%s: %+v", name, list)
		}
	}
}

func TestLinkedFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, n := range []string{"a.png", "b c.mp4", "d(1).wav", "code.go"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for text, want := range map[string]string{
		"see [a](" + dir + "/a.png), again ![a](file://" + dir + "/a.png)": "a.png",
		"[b](<" + dir + "/b c.mp4>)":                                       "b c.mp4",
		"[b](file://" + dir + "/b%20c.mp4 \"title\")":                      "b c.mp4",
		"[d](" + dir + "/d(1).wav).":                                       "d(1).wav",
		"[code](" + dir + "/code.go)":                                      "",
		"[gone](" + dir + "/gone.png)":                                     "",
		"[web](https://e.org/a.png) and " + dir + "/a.png":                 "",
	} {
		got := ""
		if m := linkedFiles(text); m != nil {
			for _, f := range m.Files {
				got += f.Name
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
}

func TestCodexGeneratedImage(t *testing.T) {
	t.Parallel()
	png := tempFile(t, "g.png", "x")
	c := &codexChat{thread: "T"}
	line := jline(t, obj{"type": "event_msg", "payload": obj{"type": "item_completed",
		"item": obj{"type": "Extension", "kind": "image_gen.generation", "savedPath": png}}})
	if !c.parseLine([]byte(line), 7) || len(c.list) != 1 || c.list[0].Role != "media" || c.list[0].Media.Files[0].Path != png {
		t.Fatalf("%+v", c.list)
	}
	other := jline(t, obj{"type": "event_msg", "payload": obj{"type": "item_completed", "item": obj{"type": "Extension", "kind": "web.search"}}})
	if c.parseLine([]byte(other), 8) {
		t.Error("a web search shows")
	}
}

func TestGeminiChat(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const id = "fcd19318-0ef3-4d9f-ad86-8c4054c8efce"
	c := newGeminiChat(home, 1).(*geminiChat)
	var open []string
	c.openLog = func(int) []string { return open }
	if _, _, err := c.Entries(); err == nil {
		t.Fatal("no error without a conversation")
	}
	open = []string{"/dev/null", home + "/presence/" + id + ".lock"}
	if list, changed := entriesOf(t, c); len(list) != 0 || !changed {
		t.Fatalf("before the first message: %+v %v", list, changed)
	}
	png := tempFile(t, "a.png", "x")
	logs := filepath.Join(home, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	data := jline(t, obj{"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT",
		"content": "<USER_REQUEST>\nhello\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnoise\n</ADDITIONAL_METADATA>"}) +
		jline(t, obj{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "thinking": "hm", "tool_calls": []obj{{"name": "read_file"}}}) +
		jline(t, obj{"step_index": 2, "source": "MODEL", "type": "GENERIC", "content": "File Path"}) +
		jline(t, obj{"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "Here: [a](file://" + png + ")"})
	if err := os.WriteFile(filepath.Join(logs, "transcript_full.jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	list, _ := entriesOf(t, c)
	if len(list) != 3 || list[0].Text != "hello" || list[0].Role != "user" || list[1].Text != "read_file" ||
		list[2].Role != "assistant" || list[2].Media == nil || list[2].Media.Files[0].Path != png {
		t.Fatalf("%+v", list)
	}
}

// openFiles sees a file this process holds.
func TestOpenFiles(t *testing.T) {
	t.Parallel()
	f, err := os.Open(tempFile(t, "held", "x"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want, _ := filepath.EvalSymlinks(f.Name())
	for _, p := range openFiles(os.Getpid()) {
		if p == want {
			return
		}
	}
	t.Error("the open file is not listed")
}
