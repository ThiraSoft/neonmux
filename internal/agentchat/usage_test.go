package agentchat

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func statusJSON(session string, ctx, five, week float64, reset int64) []byte {
	return fmt.Appendf(nil, `{"session_id":%q,"context_window":{"context_window_size":200000,"used_percentage":%g},
"rate_limits":{"five_hour":{"used_percentage":%g,"resets_at":%d},"seven_day":{"used_percentage":%g,"resets_at":%d}}}`,
		session, ctx, five, reset, week, reset+1000)
}

func TestClaudeUsage(t *testing.T) {
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)
	now := time.Unix(1_000_000, 0)
	if u := UsageOf(c, now); u != nil {
		t.Fatalf("usage before any status line: %+v", u)
	}
	save := func(data []byte, at time.Time) {
		t.Helper()
		if err := SaveClaudeUsage(f.home, data, at); err != nil {
			t.Fatal(err)
		}
	}
	reset := now.Unix() + 3600
	save(statusJSON("S1", 30, 12, 40, reset), now)
	u := UsageOf(c, now)
	if u == nil || *u.ContextLeft != 70 || u.ContextSize != 200000 || len(u.Windows) != 2 ||
		u.Windows[0] != (UsageWindow{fiveHours, 12, reset}) || u.Windows[1].Used != 40 {
		t.Fatalf("usage: %+v", u)
	}
	// Another session moved the account's limits; S1 drawn again with its
	// old ones does not bring them back.
	save(statusJSON("S2", 90, 20, 41, reset), now.Add(time.Minute))
	save(statusJSON("S1", 30, 12, 40, reset), now.Add(2*time.Minute))
	u = UsageOf(c, now)
	if u.Windows[0].Used != 20 || *u.ContextLeft != 70 || u.At != now.Unix()+60 {
		t.Fatalf("limits of the account: %+v", u)
	}
	// Past its reset, the five hours start from nothing.
	u = UsageOf(c, time.Unix(reset, 0))
	if u.Windows[0].Used != 0 || u.Windows[0].ResetsAt != 0 || u.Windows[1].Used != 41 {
		t.Fatalf("after the reset: %+v", u)
	}
}

// Before the first answer, and without a subscription, Claude Code gives no
// percentage at all.
func TestClaudeUsageNothingToSay(t *testing.T) {
	f := newChatFixture(t)
	c := newClaudeChat(f.home, 4242)
	entriesOf(t, c)
	data := []byte(`{"session_id":"S1","context_window":{"context_window_size":200000,"used_percentage":null}}`)
	if err := SaveClaudeUsage(f.home, data, time.Now()); err != nil {
		t.Fatal(err)
	}
	if u := UsageOf(c, time.Now()); u != nil {
		t.Fatalf("%+v", u)
	}
	for _, bad := range []string{`{}`, `{"session_id":"../x"}`, `{"session_id":"limits"}`, `nope`} {
		if SaveClaudeUsage(f.home, []byte(bad), time.Now()) == nil {
			t.Fatalf("%s was saved", bad)
		}
	}
}

func TestCodexUsage(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, "sessions", "2026", "12", "16")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const a, b = "01234567-aaaa-bbbb-cccc-123456789012", "01234567-aaaa-bbbb-cccc-123456789013"
	write(filepath.Join(home, "session_index.jsonl"), `{"id":"`+a+`","thread_name":"A"}
{"id":"`+b+`","thread_name":"B"}
`)
	write(filepath.Join(day, "rollout-x-"+a+".jsonl"), `{"timestamp":"2026-12-21T00:03:03Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":62000},"model_context_window":212000},"rate_limits":{"limit_id":"codex","primary":{"used_percent":7.0,"window_minutes":300,"resets_at":4000000000},"secondary":{"used_percent":9.0,"window_minutes":10080,"resets_at":4000000000}}}}
{"timestamp":"2026-12-21T00:04:03Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex_other","primary":{"used_percent":99.0,"window_minutes":300,"resets_at":4000000000}}}}
`)
	write(filepath.Join(day, "rollout-x-"+b+".jsonl"), "")
	title := "A"
	c := newCodexChat(home, func() string { return title })
	entriesOf(t, c)
	u := UsageOf(c, time.Now())
	if u == nil || *u.ContextLeft != 75 || len(u.Windows) != 2 || u.Windows[0].Used != 7 || u.Windows[1].Minutes != oneWeek || u.At == 0 {
		t.Fatalf("usage: %+v", u)
	}
	title = "B"
	entriesOf(t, c)
	if u := UsageOf(c, time.Now()); u != nil {
		t.Fatalf("the other thread's usage stayed: %+v", u)
	}
}
