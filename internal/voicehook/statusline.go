package voicehook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// StatusArg is the subcommand set as Claude Code's status line, which is the
// only place Claude Code tells its usage. It keeps that usage for the
// reading view, then runs the status line the user had, given after StatusRun.
const (
	StatusArg = "status-line"
	StatusRun = "-c"
)

const (
	statusBare = " " + StatusArg
	statusWrap = statusBare + " " + StatusRun + " "
)

// InstallStatus puts bin in front of the status line of the settings file at
// path. The other keys of the status line stay.
func InstallStatus(path, bin string) (changed bool, err error) {
	m, mode, err := readSettings(path)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return false, err
	}
	if missing {
		m, mode = map[string]any{}, 0o600
	}
	line, err := objectAt(m, "statusLine")
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	cmd, _ := line["command"].(string)
	if inner, ours := unwrapStatus(cmd); ours {
		cmd = inner
	}
	want := bin + statusBare
	if cmd != "" {
		want = bin + statusWrap + quote(cmd)
	}
	if line["command"] == want {
		return false, nil
	}
	line["type"], line["command"] = "command", want
	data, err := encode(m)
	if err != nil {
		return false, err
	}
	if missing {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return false, err
		}
	}
	return true, writeAtomic(path, data, mode)
}

// UninstallStatus gives the user's own status line back, or removes the
// status line when there was none.
func UninstallStatus(path string) (changed bool, err error) {
	m, mode, err := readSettings(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	line, _ := m["statusLine"].(map[string]any)
	cmd, _ := line["command"].(string)
	inner, ours := unwrapStatus(cmd)
	if !ours {
		return false, nil
	}
	if inner == "" {
		delete(m, "statusLine")
	} else {
		line["command"] = inner
	}
	data, err := encode(m)
	if err != nil {
		return false, err
	}
	return true, writeAtomic(path, data, mode)
}

// StatusInstalled reports whether the settings file at path has neonmux in
// front of its status line. Any error gives false.
func StatusInstalled(path string) bool {
	m, _, err := readSettings(path)
	if err != nil {
		return false
	}
	line, _ := m["statusLine"].(map[string]any)
	cmd, _ := line["command"].(string)
	_, ours := unwrapStatus(cmd)
	return ours
}

// unwrapStatus returns the status line command that cmd runs after neonmux,
// "" for none, and whether cmd is one of InstallStatus.
func unwrapStatus(cmd string) (inner string, ours bool) {
	if bin, ok := strings.CutSuffix(cmd, statusBare); ok && strings.Contains(bin, "neonmux") {
		return "", true
	}
	bin, rest, ok := strings.Cut(cmd, statusWrap)
	if !ok || !strings.Contains(bin, "neonmux") || len(rest) < 2 || rest[0] != '\'' || rest[len(rest)-1] != '\'' {
		return "", false
	}
	return strings.ReplaceAll(rest[1:len(rest)-1], `'\''`, "'"), true
}

// quote makes s one word for the shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
