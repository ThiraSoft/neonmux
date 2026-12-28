package agentchat

import (
	"fmt"
	"strings"
	"testing"
)

// A message sent from the Claude app while Claude works is queued without its
// text, and delivered with its text in blocks.
func TestQueuedFromApp(t *testing.T) {
	t.Parallel()
	op := func(o obj) string {
		o["type"], o["timestamp"] = "queue-operation", "T"+fmt.Sprint(len(o))
		return jline(t, o)
	}
	f := newChatFixture(t)
	f.write("projects/-x/S1.jsonl", []byte(
		op(obj{"operation": "enqueue"})+
			op(obj{"operation": "enqueue", "content": "typed here"})+
			op(obj{"operation": "remove", "content": "from the app"})+
			jline(t, obj{"type": "attachment", "uuid": "q1", "attachment": obj{"type": "queued_command",
				"prompt": []obj{{"type": "text", "text": "from the app"}}, "origin": obj{"kind": "human"}}})))
	list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
	if len(list) != 2 || list[0].Text != "typed here" || !list[0].Queued ||
		list[1] != (Entry{ID: "q1", Role: "user", Text: "from the app"}) {
		t.Fatalf("%+v", list)
	}
	// The one left in the queue is the head now.
	f.append("S1", op(obj{"operation": "dequeue"}))
	c := newClaudeChat(f.home, 4242)
	if list, _ = entriesOf(t, c); list[0].Queued {
		t.Errorf("still queued: %+v", list)
	}
}

// Tool calls do not push the messages and files out of the conversation, nor
// do the heavy results in between.
func TestToolsLeaveMessages(t *testing.T) {
	t.Parallel()
	png := tempFile(t, "a.png", "x")
	var b strings.Builder
	b.WriteString(userLine("u", "show me"))
	b.WriteString(toolCall(t, "s", "sent", "SendUserFile") + toolResult(t, "sent", false, obj{"attachments": []obj{{"path": png}}}))
	heavy := strings.Repeat("x", 200<<10)
	for i := range 100 {
		id := fmt.Sprint("t", i)
		b.WriteString(toolCall(t, id, id, "Read") + toolResult(t, id, false, obj{"data": heavy}))
	}
	f := newChatFixture(t)
	f.write("projects/-x/S1.jsonl", []byte(b.String()))
	list, _ := entriesOf(t, newClaudeChat(f.home, 4242))
	if len(list) != 102 || list[0].Text != "show me" || list[1].Media == nil {
		t.Fatalf("%d entries, first %+v", len(list), list[:min(2, len(list))])
	}
}

func TestToolsAreBounded(t *testing.T) {
	t.Parallel()
	var c chatTail
	c.add(Entry{ID: "m", Role: "user", Text: "x"})
	for i := range maxTools + 50 {
		c.add(Entry{ID: fmt.Sprint(i), Role: "tool", Text: "Bash"})
	}
	if len(c.list) != maxTools+1 || c.list[0].ID != "m" || c.list[1].ID != "50" {
		t.Errorf("%d entries from %+v", len(c.list), c.list[0])
	}
}
