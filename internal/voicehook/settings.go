// Package voicehook installs and removes the Claude Code hook that starts
// neonmux's voice mode. The hook is a command in the UserPromptSubmit event
// of a Claude settings.json file.
//
// The settings file is edited as generic JSON: every key that this package
// does not own is kept as it was read, so the rest of the user's settings
// survive an install or an uninstall.
package voicehook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Arg is the subcommand that the hook runs, appended to the binary path.
const Arg = "voice-hook"

// event is the Claude Code hook event that carries the voice hook.
const event = "UserPromptSubmit"

// suffix is what a hook command ends with when it belongs to this package.
const suffix = " " + Arg

// Install adds the voice hook to the settings file at path, running bin with
// Arg. If a voice hook is already there, its command is replaced when it
// differs from bin. The file and its directory are created when missing.
// changed reports whether the file was written.
func Install(path, bin string) (changed bool, err error) {
	want := bin + suffix

	m, mode, err := readSettings(path)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return false, err
	}
	if missing {
		m = map[string]any{}
		mode = 0o600
	}

	hooks, err := objectAt(m, "hooks")
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	groups, err := arrayAt(hooks, event)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}

	found := false
	for _, g := range groups {
		gm, _ := g.(map[string]any)
		inner, _ := gm["hooks"].([]any)
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			cmd, _ := hm["command"].(string)
			if !isVoice(cmd) {
				continue
			}
			found = true
			if cmd != want {
				hm["command"] = want
				changed = true
			}
		}
	}
	if !found {
		groups = append(groups, map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": want}},
		})
		hooks[event] = groups
		changed = true
	}
	if !changed {
		return false, nil
	}

	data, err := encode(m)
	if err != nil {
		return false, err
	}
	if missing {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return false, err
		}
	}
	if err := writeAtomic(path, data, mode); err != nil {
		return false, err
	}
	return true, nil
}

// Uninstall removes every voice hook command from the settings file at path,
// then the groups, the event and the hooks object that end up empty. A
// missing file is not an error and is not created. changed reports whether
// the file was written.
func Uninstall(path string) (changed bool, err error) {
	m, mode, err := readSettings(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	hooks, ok := m["hooks"].(map[string]any)
	if !ok {
		return false, nil
	}
	groups, ok := hooks[event].([]any)
	if !ok {
		return false, nil
	}

	kept := []any{}
	for _, g := range groups {
		gm, isMap := g.(map[string]any)
		inner, isArr := gm["hooks"].([]any)
		if !isMap || !isArr {
			kept = append(kept, g)
			continue
		}
		var rest []any
		for _, h := range inner {
			if hm, ok := h.(map[string]any); ok {
				if cmd, _ := hm["command"].(string); isVoice(cmd) {
					changed = true
					continue
				}
			}
			rest = append(rest, h)
		}
		if len(rest) == 0 {
			continue
		}
		gm["hooks"] = rest
		kept = append(kept, gm)
	}
	if !changed {
		return false, nil
	}

	if len(kept) == 0 {
		delete(hooks, event)
	} else {
		hooks[event] = kept
	}
	if len(hooks) == 0 {
		delete(m, "hooks")
	}

	data, err := encode(m)
	if err != nil {
		return false, err
	}
	if err := writeAtomic(path, data, mode); err != nil {
		return false, err
	}
	return true, nil
}

// Installed reports whether the settings file at path has a voice hook. Any
// error, such as a missing or unreadable file, gives false.
func Installed(path string) bool {
	m, _, err := readSettings(path)
	if err != nil {
		return false
	}
	hooks, ok := m["hooks"].(map[string]any)
	if !ok {
		return false
	}
	groups, _ := hooks[event].([]any)
	for _, g := range groups {
		gm, _ := g.(map[string]any)
		inner, _ := gm["hooks"].([]any)
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); isVoice(cmd) {
				return true
			}
		}
	}
	return false
}

// isVoice reports whether a hook command belongs to this package.
func isVoice(cmd string) bool {
	return strings.HasSuffix(cmd, suffix)
}

// readSettings parses the settings file at path and returns its permission
// bits. A missing file yields an error that matches fs.ErrNotExist. An empty
// file is read as an empty object.
func readSettings(path string) (map[string]any, fs.FileMode, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	m := map[string]any{}
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, 0, fmt.Errorf("%s: %w", path, err)
		}
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, st.Mode().Perm(), nil
}

// objectAt returns the object stored under key in m. An absent key gets an
// empty object, stored in m and returned.
func objectAt(m map[string]any, key string) (map[string]any, error) {
	v, present := m[key]
	if !present {
		obj := map[string]any{}
		m[key] = obj
		return obj, nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%q is not an object", key)
	}
	return obj, nil
}

// arrayAt returns the array stored under key in obj. An absent key gives nil.
func arrayAt(obj map[string]any, key string) ([]any, error) {
	v, present := obj[key]
	if !present || v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%q is not an array", key)
	}
	return arr, nil
}

// encode renders m as JSON indented with two spaces, ending with a newline.
// HTML characters are written as they are.
func encode(m map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeAtomic replaces the file at path with data and permission bits mode.
// The data goes to a temporary file in the same directory, which is renamed
// over path. The temporary file is removed if any step fails. A symbolic link
// (settings kept in a dotfiles repository) is followed, not replaced.
func writeAtomic(path string, data []byte, mode fs.FileMode) (err error) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
