package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ThiraSoft/neonmux/internal/ui"
	"github.com/ThiraSoft/neonmux/internal/voicehook"
)

// voiceInstruction is what Claude is told when a phone in car mode follows
// its pane: the spoken part first, the rest written in marked blocks that
// the daemon does not read out.
const voiceInstruction = `The user is listening to your replies out loud, not reading them (neonmux car mode).
Start with what you would say out loud: natural spoken sentences, as long as needed, no markdown in that part.
Never put paths, commands, identifiers or long numbers in spoken sentences.
Everything meant to be read goes in code blocks, tables, or between a line <!-- details --> and a line <!-- /details -->. You may speak again after a detail block.
While you work, short spoken progress lines are welcome.`

// voiceHookTimeout bounds the question to the daemon: the hook must never
// hold a message back.
const voiceHookTimeout = 2 * time.Second

// voiceHookOutput is what the hook prints: the instruction as additional
// context of the user's message when on, nothing otherwise.
func voiceHookOutput(on bool) []byte {
	if !on {
		return nil
	}
	out, _ := json.Marshal(map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     "UserPromptSubmit",
			"additionalContext": voiceInstruction,
		},
	})
	return out
}

// voiceAnswer reads the daemon's answer to a "voice" request.
func voiceAnswer(lines []string, err error) bool {
	return err == nil && len(lines) > 0 && lines[0] == "on"
}

// shellQuote quotes p for the shell that runs Claude's hooks, when it holds
// anything but plain path characters.
func shellQuote(p string) string {
	for _, r := range p {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+", r)) {
			return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
		}
	}
	return p
}

// claudeSettings is the settings file of Claude Code.
func claudeSettings() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "settings.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

// voiceHookCommand runs `neonmux voice-hook [install|uninstall]`. Without an
// argument it is the UserPromptSubmit hook of Claude Code: it always exits
// 0, and prints nothing unless a phone is in car mode on this pane.
func voiceHookCommand(args []string) int {
	if len(args) == 0 {
		// Claude writes the event on stdin: drain it so it never blocks.
		go io.Copy(io.Discard, io.LimitReader(os.Stdin, 1<<20))
		pane := os.Getenv("NEONMUX_PANE")
		if pane == "" {
			return 0
		}
		done := make(chan bool, 1)
		go func() { done <- voiceAnswer(ui.Send(ui.Request{Cmd: "voice", Pane: pane})) }()
		select {
		case on := <-done:
			os.Stdout.Write(voiceHookOutput(on))
		case <-time.After(voiceHookTimeout):
		}
		return 0
	}
	path, err := claudeSettings()
	if err != nil {
		fmt.Fprintln(os.Stderr, "neonmux:", err)
		return 1
	}
	switch args[0] {
	case "install":
		bin, err := os.Executable()
		if err == nil {
			bin, err = filepath.EvalSymlinks(bin)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "neonmux:", err)
			return 1
		}
		changed, err := voicehook.Install(path, shellQuote(bin))
		if err != nil {
			fmt.Fprintln(os.Stderr, "neonmux:", err)
			return 1
		}
		if changed {
			fmt.Println("installed")
		} else {
			fmt.Println("already installed")
		}
	case "uninstall":
		changed, err := voicehook.Uninstall(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "neonmux:", err)
			return 1
		}
		if changed {
			fmt.Println("removed")
		} else {
			fmt.Println("not installed")
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: neonmux voice-hook [install|uninstall]")
		return 2
	}
	return 0
}
