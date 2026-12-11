package remote

import (
	"regexp"
	"strings"
	"unicode"
)

// Markers that bracket a part of a message meant to be read on screen only.
const (
	speechDetailsOpen  = "<!-- details -->"
	speechDetailsClose = "<!-- /details -->"
)

// Patterns that turn one line of markdown into plain text.
var (
	speechListItem  = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)
	speechLink      = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	speechCode      = regexp.MustCompile("`([^`]*)`")
	speechBold      = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	speechItalic    = regexp.MustCompile(`\*([^*]+)\*`)
	speechUnderline = regexp.MustCompile(`\b_([^_]+)_\b`)
)

// spokenText returns the part of a markdown message to be said aloud. With full,
// the whole message is kept except code, tables and details blocks. Without it,
// only the text up to the first code, table, heading, rule or details marker is kept.
func spokenText(md string, full bool) string {
	var kept []string
	inCode, inDetails := false, false
	for _, line := range strings.Split(md, "\n") {
		t := strings.TrimSpace(line)
		if isFence(t) {
			if !full {
				break
			}
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		if !full {
			if stopsSpeech(t) {
				break
			}
			kept = append(kept, plainLine(t))
			continue
		}
		switch {
		case t == speechDetailsOpen:
			inDetails = true
		case t == speechDetailsClose:
			inDetails = false
		case inDetails, strings.HasPrefix(t, "|"), t == "---", t == "***":
		default:
			kept = append(kept, plainLine(t))
		}
	}
	var out []string
	for _, l := range kept {
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// isFence reports whether a trimmed line opens or closes a code block.
func isFence(t string) bool {
	return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")
}

// stopsSpeech reports whether a trimmed line ends the spoken part of a message
// in the short mode: a table line, a heading, a rule or a details marker.
func stopsSpeech(t string) bool {
	return strings.HasPrefix(t, "|") || strings.HasPrefix(t, "#") ||
		t == "---" || t == "***" || t == speechDetailsOpen || t == speechDetailsClose
}

// plainLine removes the markdown syntax of one trimmed line, keeping its text.
func plainLine(t string) string {
	if strings.HasPrefix(t, "#") {
		t = strings.TrimSpace(strings.TrimLeft(t, "#"))
	}
	t = speechListItem.ReplaceAllString(t, "")
	t = speechLink.ReplaceAllString(t, "$1")
	t = speechCode.ReplaceAllString(t, "$1")
	t = speechBold.ReplaceAllString(t, "$1")
	t = speechItalic.ReplaceAllString(t, "$1")
	t = speechUnderline.ReplaceAllString(t, "$1")
	return strings.TrimSpace(t)
}

// sentences splits text into sentences, after a sentence-ending punctuation mark
// followed by a space or the end of the text, and at each newline.
func sentences(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		var cur strings.Builder
		runes := []rune(line)
		for i, r := range runes {
			cur.WriteRune(r)
			if isSentenceEnd(r) && (i+1 == len(runes) || unicode.IsSpace(runes[i+1])) {
				out = appendSentence(out, cur.String())
				cur.Reset()
			}
		}
		out = appendSentence(out, cur.String())
	}
	return out
}

// isSentenceEnd reports whether r is a mark that can end a sentence.
func isSentenceEnd(r rune) bool {
	return r == '.' || r == '!' || r == '?' || r == '…'
}

// appendSentence adds the trimmed piece to out, unless it is empty.
func appendSentence(out []string, piece string) []string {
	if s := strings.TrimSpace(piece); s != "" {
		return append(out, s)
	}
	return out
}
