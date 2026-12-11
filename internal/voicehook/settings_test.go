package voicehook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readJSON decodes the settings file at path.
func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, b)
	}
	return m
}

// commands lists every command of the UserPromptSubmit groups.
func commands(t *testing.T, m map[string]any) []string {
	t.Helper()
	hooks, _ := m["hooks"].(map[string]any)
	groups, _ := hooks["UserPromptSubmit"].([]any)
	var out []string
	for _, g := range groups {
		inner, _ := g.(map[string]any)["hooks"].([]any)
		for _, h := range inner {
			if c, ok := h.(map[string]any)["command"].(string); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

func TestInstallNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.json")
	changed, err := Install(path, "/usr/bin/neonmux")
	if err != nil || !changed {
		t.Fatalf("Install = %v, %v", changed, err)
	}
	if !Installed(path) {
		t.Fatal("Installed false after Install")
	}
	m := readJSON(t, path)
	if got := commands(t, m); len(got) != 1 || got[0] != "/usr/bin/neonmux voice-hook" {
		t.Fatalf("commands = %q", got)
	}
	g := m["hooks"].(map[string]any)["UserPromptSubmit"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if g["type"] != "command" {
		t.Fatalf("type = %v", g["type"])
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
	}
	dst, _ := os.Stat(filepath.Dir(path))
	if dst.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v, want 0700", dst.Mode().Perm())
	}
}

const others = `{"model":"x","hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"other"}]}],"Stop":[{"hooks":[{"type":"command","command":"stop"}]}]},"unknown":{"deep":[1,2]}}`

func TestInstallKeepsOthers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(others), 0o600)
	if _, err := Install(path, "/usr/bin/neonmux"); err != nil {
		t.Fatal(err)
	}
	m := readJSON(t, path)
	if m["model"] != "x" {
		t.Fatalf("model lost: %v", m)
	}
	if _, ok := m["unknown"].(map[string]any)["deep"]; !ok {
		t.Fatalf("unknown key lost: %v", m)
	}
	if _, ok := m["hooks"].(map[string]any)["Stop"]; !ok {
		t.Fatalf("Stop lost: %v", m)
	}
	got := commands(t, m)
	if len(got) != 2 || got[0] != "other" || got[1] != "/usr/bin/neonmux voice-hook" {
		t.Fatalf("commands = %q", got)
	}
}

func TestInstallTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	Install(path, "/usr/bin/neonmux")
	changed, err := Install(path, "/usr/bin/neonmux")
	if err != nil || changed {
		t.Fatalf("second Install = %v, %v", changed, err)
	}
	if got := commands(t, readJSON(t, path)); len(got) != 1 {
		t.Fatalf("commands = %q", got)
	}
}

func TestInstallNewBin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	Install(path, "/a/neonmux")
	changed, err := Install(path, "/b/neonmux")
	if err != nil || !changed {
		t.Fatalf("Install new bin = %v, %v", changed, err)
	}
	if got := commands(t, readJSON(t, path)); len(got) != 1 || got[0] != "/b/neonmux voice-hook" {
		t.Fatalf("commands = %q", got)
	}
}

func TestUninstall(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	os.WriteFile(path, []byte(others), 0o600)
	Install(path, "/usr/bin/neonmux")
	changed, err := Uninstall(path)
	if err != nil || !changed {
		t.Fatalf("Uninstall = %v, %v", changed, err)
	}
	m := readJSON(t, path)
	if got := commands(t, m); len(got) != 1 || got[0] != "other" {
		t.Fatalf("commands = %q", got)
	}
	if Installed(path) {
		t.Fatal("still installed")
	}
	changed, err = Uninstall(path)
	if err != nil || changed {
		t.Fatalf("second Uninstall = %v, %v", changed, err)
	}

	alone := filepath.Join(dir, "alone.json")
	os.WriteFile(alone, []byte(`{"model":"x"}`), 0o600)
	Install(alone, "/usr/bin/neonmux")
	if _, err := Uninstall(alone); err != nil {
		t.Fatal(err)
	}
	m = readJSON(t, alone)
	if _, ok := m["hooks"]; ok {
		t.Fatalf("empty hooks kept: %v", m)
	}
	if m["model"] != "x" {
		t.Fatalf("model lost: %v", m)
	}
}

func TestUninstallMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	changed, err := Uninstall(path)
	if err != nil || changed {
		t.Fatalf("Uninstall of no file = %v, %v", changed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("Uninstall created the file")
	}
}

func TestInstallBadJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte("{"), 0o600)
	if _, err := Install(path, "/usr/bin/neonmux"); err == nil {
		t.Fatal("no error on bad JSON")
	}
	if b, _ := os.ReadFile(path); string(b) != "{" {
		t.Fatalf("file changed: %q", b)
	}
	if _, err := Uninstall(path); err == nil {
		t.Fatal("Uninstall: no error on bad JSON")
	}
	if Installed(path) {
		t.Fatal("Installed true on bad JSON")
	}
}

func TestInstallKeepsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{}`), 0o644)
	os.Chmod(path, 0o644)
	if _, err := Install(path, "/usr/bin/neonmux"); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, want 0644", st.Mode().Perm())
	}
}

func TestInstallLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	Install(path, "/usr/bin/neonmux")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "settings.json" {
			t.Fatalf("left behind: %s", e.Name())
		}
	}
	if !strings.HasSuffix(Arg, "voice-hook") {
		t.Fatalf("Arg = %q", Arg)
	}
}

func TestInstallFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles.json")
	os.WriteFile(real, []byte(`{"model":"x"}`), 0o600)
	link := filepath.Join(dir, "settings.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if _, err := Install(link, "/usr/bin/neonmux"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if !Installed(real) {
		t.Fatal("the target was not changed")
	}
}
