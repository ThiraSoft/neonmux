package agentchat

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func imageResult(t *testing.T, id string, sidechain bool, images ...string) string {
	var blocks []obj
	for _, s := range images {
		blocks = append(blocks, obj{"type": "image", "source": obj{"type": "base64", "media_type": "image/png",
			"data": base64.StdEncoding.EncodeToString([]byte(s))}})
	}
	return jline(t, obj{"type": "user", "uuid": "r" + id, "isSidechain": sidechain, "toolUseResult": obj{"type": "image"},
		"message": obj{"content": []obj{{"type": "tool_result", "tool_use_id": id, "content": blocks}}}})
}

func readCall(t *testing.T, id, path string) string {
	return jline(t, obj{"type": "assistant", "uuid": "c" + id, "message": obj{"content": []obj{
		{"type": "tool_use", "id": id, "name": "Read", "input": obj{"file_path": path}}}}})
}

func wantSeen(t *testing.T, e Entry, name, content string) {
	t.Helper()
	if e.Role != "seen" || e.Media == nil || len(e.Media.Files) != 1 {
		t.Fatalf("%+v", e)
	}
	f := e.Media.Files[0]
	data, err := f.ReadEmbedded()
	if err != nil || string(data) != content || f.Name != name || f.Size != int64(len(content)) {
		t.Errorf("%q, %v, %+v", data, err, f)
	}
}

func TestClaudeSeen(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	f.write("projects/-x/S1.jsonl", []byte(userLine("u", "é look")+
		readCall(t, "t1", "/gone/shot.png")+imageResult(t, "t1", false, "first")+
		imageResult(t, "sub", true, "a subagent's")))
	c := newClaudeChat(f.home, 4242)
	list, _ := entriesOf(t, c)
	if len(list) != 3 || list[2].ID != "rt1" {
		t.Fatalf("%+v", list)
	}
	wantSeen(t, list[2], "shot.png", "first")
	// Written over since, and by a tool that names no file.
	f.append("S1", readCall(t, "t2", "/gone/shot.png")+imageResult(t, "t2", false, "again!")+imageResult(t, "mcp", false, "page"))
	list, changed := entriesOf(t, c)
	if !changed || len(list) != 6 {
		t.Fatalf("%v %+v", changed, list)
	}
	wantSeen(t, list[2], "shot.png", "first")
	wantSeen(t, list[4], "shot.png", "again!")
	wantSeen(t, list[5], "image.png", "page")
}

func TestCodexSeen(t *testing.T) {
	t.Parallel()
	view := jline(t, obj{"type": "event_msg", "payload": obj{"type": "item_completed", "item": obj{"type": "ImageView", "path": "file:///tmp/p.jpg"}}})
	out := jline(t, obj{"type": "response_item", "payload": obj{"type": "custom_tool_call_output", "output": []obj{
		{"type": "input_text", "text": "done"},
		{"type": "input_image", "image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString([]byte("pixels"))}}}})
	c := &codexChat{thread: "T", chatTail: chatTail{path: tempFile(t, "rollout.jsonl", view+out)}}
	if changed, err := c.readNew(c.parseLine); err != nil || !changed || len(c.list) != 1 {
		t.Fatalf("%v %+v", err, c.list)
	}
	wantSeen(t, c.list[0], "p.jpg", "pixels")
	text := jline(t, obj{"type": "response_item", "payload": obj{"type": "function_call_output", "output": `"input_image"`}})
	if c.parseLine([]byte(text), 0) {
		t.Error("a text result shows")
	}
}

func TestGeminiSeen(t *testing.T) {
	t.Parallel()
	png := tempFile(t, "media_1.png", "x")
	c := &geminiChat{conv: "G"}
	step := func(source string) string {
		return jline(t, obj{"step_index": 4, "source": source, "type": "GENERIC", "content": "ok",
			"media": []obj{{"mime_type": "image/png", "uri": png}, {"mime_type": "application/pdf", "uri": png}}})
	}
	if c.parseLine([]byte(step("SYSTEM"))) {
		t.Error("not the model's")
	}
	if !c.parseLine([]byte(step("MODEL"))) || len(c.list) != 1 || c.list[0].Role != "seen" ||
		len(c.list[0].Media.Files) != 1 || c.list[0].Media.Files[0].Path != png {
		t.Fatalf("%+v", c.list)
	}
}

// Images seen do not push the messages out, and are bounded.
func TestSeenAreBounded(t *testing.T) {
	t.Parallel()
	var c chatTail
	c.add(Entry{ID: "m", Role: "user", Text: "x"})
	for i := range maxSeen + 5 {
		c.add(Entry{ID: fmt.Sprint(i), Role: "seen"})
	}
	if len(c.list) != maxSeen+1 || c.list[0].ID != "m" || c.list[1].ID != "5" {
		t.Errorf("%d entries from %+v", len(c.list), c.list[0])
	}
}

func TestReadEmbeddedGone(t *testing.T) {
	t.Parallel()
	p := tempFile(t, "t.jsonl", strings.Repeat("x", 50)+"\n")
	for _, in := range []Embed{{0, 1}, {20, 1}, {500, 1}} {
		if _, err := (File{Path: p, In: in}).ReadEmbedded(); err != ErrNoImage {
			t.Errorf("%+v: %v", in, err)
		}
	}
}
