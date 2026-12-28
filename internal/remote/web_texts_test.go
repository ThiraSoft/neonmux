package remote

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// Texts of index.html that are the same in every language: names, keys of a
// keyboard, and what one would type.
var sameTexts = map[string]bool{
	"neonmux": true, "esc": true, "tab": true, "ctrl": true, "alt": true, "continue": true,
}

// Every text of the app goes through tr() and has its translation, and every
// translation is used.
func TestWebTexts(t *testing.T) {
	t.Parallel()
	read := func(name string) string {
		b, err := webFiles.ReadFile("web/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const str = `'((?:[^'\\\n]|\\.)*)'`
	unquote := strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace

	src := read("i18n.js")
	langs := regexp.MustCompile(`LANGS = \{(.*?)\}`).FindStringSubmatch(src)
	if langs == nil {
		t.Fatal("no LANGS in i18n.js")
	}
	for _, m := range regexp.MustCompile(`(\w+): '`).FindAllStringSubmatch(langs[1], -1) {
		if _, ok := pushTexts[m[1]]; !ok {
			t.Errorf("language %s has no notification texts (pushTexts)", m[1])
		}
	}
	texts := map[string]map[string]bool{}
	for _, m := range regexp.MustCompile(`(?s)\n  (\w+): \{\n(.*?)\n  \},`).FindAllStringSubmatch(src, -1) {
		texts[m[1]] = map[string]bool{}
		for _, kv := range regexp.MustCompile(`(?m)^    `+str+`: `+str+`,$`).FindAllStringSubmatch(m[2], -1) {
			texts[m[1]][unquote(kv[1])] = true
		}
	}
	if len(texts["fr"]) < 100 {
		t.Fatalf("only %d French texts read", len(texts["fr"]))
	}

	used := map[string]string{}
	call := regexp.MustCompile(`\btr\(([^\n]*)`)
	lit := regexp.MustCompile(str)
	// Written on the page without tr(), or in another language than English.
	bare := regexp.MustCompile("(?:textContent = |carStatus\\(|hint\\(|pushHint\\(|notice\\(|setConn\\(|status\\('[^']*', |'aria-label', |label: )['`][^'`$]*[A-Za-z]{2}")
	accent := regexp.MustCompile("['`][^'`\\n]*[éèêàçùÉÀ][^'`\\n]*['`]")
	all := ""
	err := fs.WalkDir(webFiles, "web", func(path string, d fs.DirEntry, err error) error {
		name := strings.TrimPrefix(path, "web/")
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".js") || strings.HasPrefix(name, "vendor/") ||
			name == "tests.js" || name == "selftest.js" || name == "i18n.js" {
			return err
		}
		b := read(name)
		all += b
		for _, line := range strings.Split(b, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, re := range []*regexp.Regexp{bare, accent} {
				if m := re.FindString(line); m != "" {
					t.Errorf("%s: %q does not go through tr()", name, m)
				}
			}
			// tr('…'): a plain text. Choices (tr(a ? '…' : '…')) are covered
			// by the check of unused texts below.
			for _, c := range call.FindAllStringSubmatch(line, -1) {
				if strings.HasPrefix(c[1], "'") {
					used[unquote(lit.FindStringSubmatch(c[1])[1])] = name
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	html := read("index.html")
	body := html[strings.Index(html, "<body>"):]
	for _, m := range regexp.MustCompile(`>([^<>]*)<|(?:aria-label|placeholder)="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		s := strings.TrimSpace(m[1] + m[2])
		if regexp.MustCompile(`[A-Za-z]{2}`).MatchString(s) && !sameTexts[s] {
			used[s] = "index.html"
		}
	}
	for lang, have := range texts {
		for s, where := range used {
			if !have[s] {
				t.Errorf("%s: no %s text for %q", where, lang, s)
			}
		}
		for s := range have {
			if _, ok := used[s]; !ok && !strings.Contains(all, "'"+strings.ReplaceAll(s, `'`, `\'`)+"'") {
				t.Errorf("%s text never shown: %q", lang, s)
			}
		}
	}
}

func TestPushBodyLanguage(t *testing.T) {
	t.Parallel()
	s := SessionInfo{Name: "golem", Agent: &AgentInfo{State: "blocked", Kind: "permission", Msg: "ls"}}
	if got := pushBody(s, "fr"); got != "golem attend une permission: ls" {
		t.Fatal(got)
	}
	if got := pushBody(s, ""); got != "golem needs a permission: ls" {
		t.Fatal(got)
	}
}
