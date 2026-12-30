package agentchat

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The images an agent looked at. Claude Code and Codex write each one in
// their transcript, in the result of the call that read it: it is served from
// there, as the agent saw it, the file it came from often being gone or
// written over since. Gemini's CLI keeps a copy in a file.

// Embed places an image inside a transcript. The zero value is for a file of
// its own.
type Embed struct {
	Line int64 // byte offset of its line
	N    int   // its rank among the images of the line, from 1
}

// ErrNoImage is returned for an image its transcript no longer holds.
var ErrNoImage = errors.New("no such image in the transcript")

// embedded is an image found in a line, still in base64.
type embedded struct{ typ, data string }

// size is the length of the image once decoded.
func (e embedded) size() int64 {
	return int64(len(strings.TrimRight(e.data, "=")) * 3 / 4)
}

// seenTypes are the images the phone can show.
var seenTypes = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}

// embeddedImages are the images in the tool results of a transcript line,
// Claude Code's or Codex's.
func embeddedImages(line []byte) []embedded {
	var l struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Payload struct {
			Output json.RawMessage `json:"output"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return nil
	}
	var out []embedded
	keep := func(typ, data string) {
		if seenTypes[typ] != "" && data != "" {
			out = append(out, embedded{typ, data})
		}
	}
	var results []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(l.Message.Content, &results) == nil {
		for _, r := range results {
			var blocks []struct {
				Type   string `json:"type"`
				Source struct {
					Type string `json:"type"`
					Data string `json:"data"`
					Mime string `json:"media_type"`
				} `json:"source"`
			}
			if r.Type != "tool_result" || json.Unmarshal(r.Content, &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				if b.Type == "image" && b.Source.Type == "base64" {
					keep(b.Source.Mime, b.Source.Data)
				}
			}
		}
	}
	var parts []struct {
		Type string `json:"type"`
		URL  string `json:"image_url"`
	}
	if json.Unmarshal(l.Payload.Output, &parts) == nil {
		for _, p := range parts {
			uri, ok := strings.CutPrefix(p.URL, "data:")
			typ, data, cut := strings.Cut(uri, ";base64,")
			if p.Type == "input_image" && ok && cut {
				keep(typ, data)
			}
		}
	}
	return out
}

// seenImages are the images of the transcript line at offset, nil for none.
// names are those of the files they came from, as far as they are known.
func seenImages(path string, line []byte, offset int64, names []string) *Media {
	images := embeddedImages(line)
	if len(images) == 0 {
		return nil
	}
	var files []File
	for i, e := range images[:min(len(images), maxFiles)] {
		name := "image" + seenTypes[e.typ]
		if len(names) == len(images) && names[i] != "" {
			name = names[i]
		}
		files = append(files, File{Name: name, Type: e.typ, Size: e.size(), Path: path, In: Embed{Line: offset, N: i + 1}})
	}
	return &Media{Files: files}
}

// ReadEmbedded reads an image that lies inside a transcript.
func (f File) ReadEmbedded() ([]byte, error) {
	t, err := os.Open(f.Path)
	if err != nil {
		return nil, err
	}
	defer t.Close()
	if _, err := t.Seek(f.In.Line, io.SeekStart); err != nil {
		return nil, err
	}
	line, err := bufio.NewReaderSize(t, 256<<10).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return nil, err
	}
	images := embeddedImages(line)
	if f.In.N < 1 || f.In.N > len(images) {
		return nil, ErrNoImage
	}
	return base64.StdEncoding.DecodeString(images[f.In.N-1].data)
}

// imageMark is in every Claude Code line that holds an image. A quote inside
// a text is escaped: it is only ever a block's own key.
var imageMark = []byte(`"type":"image"`)

// showSeen adds the images of a tool result's line, and says whether it had
// any.
func (c *claudeChat) showSeen(l claudeLine, results []string, line []byte, offset int64) bool {
	var names []string
	for _, id := range results {
		names = append(names, c.reading[id])
		delete(c.reading, id)
	}
	if !bytes.Contains(line, imageMark) {
		return false
	}
	m := seenImages(c.path, line, offset, names)
	if m == nil {
		return false
	}
	c.add(Entry{ID: l.UUID, Role: "seen", Media: m})
	return true
}

// noteReading remembers the name of the image a call is about to read: its
// result does not tell it.
func (c *claudeChat) noteReading(b claudeBlock) {
	var in struct {
		Path string `json:"file_path"`
	}
	if b.ID == "" || json.Unmarshal(b.Input, &in) != nil ||
		!strings.HasPrefix(mediaTypes[strings.ToLower(filepath.Ext(in.Path))], "image/") {
		return
	}
	if c.reading == nil {
		c.reading = make(map[string]string)
	}
	c.reading[b.ID] = filepath.Base(in.Path)
}

// seenFiles are the images among the files Gemini's CLI says a step gave its
// model, nil for none.
func seenFiles(media []geminiMedia) *Media {
	var files []File
	for _, m := range media {
		path := strings.TrimPrefix(m.URI, "file://")
		if seenTypes[m.Mime] == "" || !filepath.IsAbs(path) || len(files) == maxFiles {
			continue
		}
		files = append(files, newFile(path, m.Mime, 0))
	}
	if len(files) == 0 {
		return nil
	}
	return &Media{Files: files}
}

// aside tells the entries that do not count as messages, each kind having its
// own bound: an agent at work must not push out what was said.
func aside(role string) int {
	switch role {
	case "tool":
		return maxTools
	case "seen":
		return maxSeen
	}
	return 0
}

// bound drops the oldest entry of that role past max.
func (c *chatTail) bound(role string, max int) {
	n, first := 0, -1
	for i, e := range c.list {
		if e.Role == role {
			if n++; first < 0 {
				first = i
			}
		}
	}
	if n > max {
		// A new list: the phone's connection may still hold this one.
		c.list = slices.Concat(c.list[:first], c.list[first+1:])
	}
}
