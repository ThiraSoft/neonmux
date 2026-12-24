package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
	"github.com/ThiraSoft/neonmux/internal/voicehook"
)

// statusLineCommand runs `neonmux status-line [install|uninstall]`. Without
// either it is the status line of Claude Code: it keeps the usage it is
// given for the phone, then runs the user's own status line (-c command) on
// the same input. Its failures never show there.
func statusLineCommand(args []string) int {
	path, err := claudeSettings()
	if err != nil {
		fmt.Fprintln(os.Stderr, "neonmux:", err)
		return 1
	}
	if len(args) == 0 || len(args) == 2 && args[0] == voicehook.StatusRun {
		data, _ := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
		_ = agentchat.SaveClaudeUsage(filepath.Dir(path), data, time.Now())
		if len(args) == 0 {
			return 0
		}
		c := exec.Command("sh", "-c", args[1])
		c.Stdin, c.Stdout, c.Stderr = bytes.NewReader(data), os.Stdout, os.Stderr
		err := c.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return max(1, exit.ExitCode())
		}
		// A status line that does not read its input is no failure.
		return 0
	}
	var changed bool
	var done, already string
	switch args[0] {
	case "install":
		var bin string
		if bin, err = os.Executable(); err == nil {
			bin, err = filepath.EvalSymlinks(bin)
		}
		if err == nil {
			changed, err = voicehook.InstallStatus(path, shellQuote(bin))
		}
		done, already = "installed", "already installed"
	case "uninstall":
		changed, err = voicehook.UninstallStatus(path)
		done, already = "removed", "not installed"
	default:
		fmt.Fprintln(os.Stderr, "usage: neonmux status-line [install|uninstall]")
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "neonmux:", err)
		return 1
	}
	if changed {
		fmt.Println(done)
	} else {
		fmt.Println(already)
	}
	return 0
}
