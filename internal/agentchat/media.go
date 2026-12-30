package agentchat

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Media is the files that go with an entry: those Claude Code sent with its
// SendUserFile tool, those an agent linked in its message, the image Codex
// generated.
type Media struct {
	Files []File `json:"files"`
}

// File is one of them. Path stays on the machine: the phone names a file by
// its entry and its place in the list.
type File struct {
	Name string `json:"name"`
	Type string `json:"type"` // a media type, "" when unknown
	Size int64  `json:"size"`
	W    int    `json:"w,omitempty"` // of an image, when the agent told
	H    int    `json:"h,omitempty"`
	Gone bool   `json:"gone,omitempty"` // not on the machine any more
	Path string `json:"-"`
	In   Embed  `json:"-"` // where in Path, when that is a transcript
}

const (
	maxFiles     = 24 // files kept of one entry
	sendFileTool = "SendUserFile"
)

// mediaTypes are the files a link in a message shows.
var mediaTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac",
	".ogg": "audio/ogg", ".opus": "audio/ogg", ".pdf": "application/pdf",
}

// newFile describes the file at path as it is now. typ and size are what the
// agent told of it.
func newFile(path, typ string, size int64) File {
	f := File{Name: filepath.Base(path), Type: typ, Size: size, Path: path}
	if t := mediaTypes[strings.ToLower(filepath.Ext(path))]; t != "" {
		f.Type = t
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		f.Gone = true
	} else {
		f.Size = st.Size()
	}
	return f
}

// sentFiles reads the result of a SendUserFile call, nil when it sent nothing.
func sentFiles(result json.RawMessage) (caption string, m *Media) {
	var r struct {
		Caption     string `json:"caption"`
		Attachments []struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
			Type string `json:"media_type"`
			W    int    `json:"image_width"`
			H    int    `json:"image_height"`
		} `json:"attachments"`
	}
	if json.Unmarshal(result, &r) != nil {
		return "", nil
	}
	var files []File
	for _, a := range r.Attachments {
		if !filepath.IsAbs(a.Path) || len(files) == maxFiles {
			continue
		}
		f := newFile(a.Path, a.Type, a.Size)
		f.W, f.H = max(0, a.W), max(0, a.H)
		files = append(files, f)
	}
	if len(files) == 0 {
		return "", nil
	}
	return r.Caption, &Media{Files: files}
}

// A markdown link or image to an absolute path or a file: URL, its target
// between angle brackets or not. A path may hold one level of parentheses.
var fileLink = regexp.MustCompile(`\]\((?:<((?:file://)?/[^>\n]+)>|((?:file://)?/(?:[^()\s]|\([^()\s]*\))+))(?:\s+"[^"\n]*")?\)`)

// linkedFiles are the images, sounds, videos and PDFs of the machine that a
// message links to, nil for none. A link to nothing is left out: the text
// may be about a file yet to come.
func linkedFiles(text string) *Media {
	if !strings.Contains(text, "](") {
		return nil
	}
	var files []File
	seen := map[string]bool{}
	for _, m := range fileLink.FindAllStringSubmatch(text, -1) {
		path := strings.TrimPrefix(m[1]+m[2], "file://")
		if mediaTypes[strings.ToLower(filepath.Ext(path))] == "" {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			if p, err := url.PathUnescape(path); err == nil {
				path = p
			}
		}
		path = filepath.Clean(path)
		if seen[path] || len(files) == maxFiles {
			continue
		}
		seen[path] = true
		if f := newFile(path, "", 0); !f.Gone {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil
	}
	return &Media{Files: files}
}
