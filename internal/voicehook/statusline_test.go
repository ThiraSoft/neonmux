package voicehook

import (
	"os"
	"path/filepath"
	"testing"
)

func statusCommand(t *testing.T, path string) any {
	t.Helper()
	line, _ := readJSON(t, path)["statusLine"].(map[string]any)
	return line["command"]
}

func TestStatusLineWraps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	const own = `printf '%s' "$(cat)" | jq -r '.model'`
	if err := os.WriteFile(path, []byte(`{"model":"opus","statusLine":{"type":"command","padding":0,"command":"printf '%s' \"$(cat)\" | jq -r '.model'"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if StatusInstalled(path) {
		t.Fatal("installed before the install")
	}
	for i, bin := range []string{"/a/neonmux", "/b/neonmux", "/b/neonmux"} {
		changed, err := InstallStatus(path, bin)
		if err != nil || changed != (i < 2) {
			t.Fatalf("install %d: %v %v", i, changed, err)
		}
	}
	want := `/b/neonmux status-line -c 'printf '\''%s'\'' "$(cat)" | jq -r '\''.model'\'''`
	if got := statusCommand(t, path); got != want || !StatusInstalled(path) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if changed, err := UninstallStatus(path); err != nil || !changed {
		t.Fatal(changed, err)
	}
	m := readJSON(t, path)
	line := m["statusLine"].(map[string]any)
	if line["command"] != own || line["padding"] != float64(0) || m["model"] != "opus" {
		t.Fatalf("after uninstall: %v", m)
	}
	if changed, err := UninstallStatus(path); err != nil || changed {
		t.Fatal("second uninstall", changed, err)
	}
}

func TestStatusLineNoneBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude", "settings.json")
	if changed, err := InstallStatus(path, "/a/neonmux"); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := statusCommand(t, path); got != "/a/neonmux status-line" || !StatusInstalled(path) {
		t.Fatal(got)
	}
	if changed, err := UninstallStatus(path); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if _, there := readJSON(t, path)["statusLine"]; there {
		t.Fatal("the status line stayed")
	}
}
