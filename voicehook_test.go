package main

import (
	"encoding/json"
	"testing"
)

func TestVoiceHookOutput(t *testing.T) {
	if out := voiceHookOutput(false); len(out) != 0 {
		t.Fatalf("off printed %q", out)
	}
	var v struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	out := voiceHookOutput(true)
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if v.HookSpecificOutput.HookEventName != "UserPromptSubmit" || v.HookSpecificOutput.AdditionalContext != voiceInstruction {
		t.Fatalf("output %s", out)
	}
}

func TestVoiceHookAnswer(t *testing.T) {
	cases := []struct {
		lines []string
		err   error
		want  bool
	}{
		{[]string{"on"}, nil, true},
		{[]string{"off"}, nil, false},
		{nil, nil, false},
		{[]string{"on"}, errTest, false},
	}
	for _, c := range cases {
		if got := voiceAnswer(c.lines, c.err); got != c.want {
			t.Errorf("voiceAnswer(%q, %v) = %v", c.lines, c.err, got)
		}
	}
}

var errTest = jsonErr("x")

type jsonErr string

func (e jsonErr) Error() string { return string(e) }

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"/usr/bin/neonmux":          "/usr/bin/neonmux",
		"/Applications/Neon Mux/nm": "'/Applications/Neon Mux/nm'",
		"/a/it's/nm":                `'/a/it'\''s/nm'`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
