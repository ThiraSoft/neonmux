package remote

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // previews
	"io"
	"os"
	"slices"
	"sync"

	_ "golang.org/x/image/webp" // previews

	"github.com/ThiraSoft/neonmux/internal/agentchat"
)

const (
	// mediaChunk is the most bytes of a file in one frame: the stream is
	// shared with the terminal and the voice, which wait for one at most.
	mediaChunk = 64 << 10
	// mediaMax is the largest file served: the phone keeps it in memory.
	mediaMax = 200 << 20
	// mediaQueue holds the requests waiting; the phone has at most 12 out.
	mediaQueue = 32
	// maxEmbedded holds the images read out of a transcript, the phone having
	// 3 downloads at once.
	maxEmbedded = 4
	// maxPreviews bounds the previews kept, maxImagePayload each at most.
	maxPreviews = 16
)

type mediaKey struct {
	entry string
	file  int
}

// mediaServer sends one phone the files of the chat it was shown, and those
// only: the phone names an entry and a place in its list, never a path. The
// phone asks for each piece, so it sets the pace, and a download it gives up
// just stops.
type mediaServer struct {
	w    io.Writer
	reqs chan mediaJob
	// shown is used by the connection's loop only.
	shown map[mediaKey]agentchat.File
	// embedded is used by the sending goroutine only.
	embedded embedCache
}

type mediaJob struct {
	msg   MediaMsg
	file  agentchat.File
	known bool
}

// embedCache keeps the last images read out of a transcript, the most recent
// last: each is asked for piece by piece, and reading one parses its line.
type embedCache []embedImage

type embedImage struct {
	path string
	in   agentchat.Embed
	data []byte
}

func (c *embedCache) get(f agentchat.File) ([]byte, error) {
	for _, e := range *c {
		if e.path == f.Path && e.in == f.In {
			return e.data, nil
		}
	}
	data, err := f.ReadEmbedded()
	if err != nil {
		return nil, err
	}
	*c = append(*c, embedImage{f.Path, f.In, data})
	if len(*c) > maxEmbedded {
		*c = slices.Delete(*c, 0, 1)
	}
	return data, nil
}

func newMediaServer(w io.Writer) *mediaServer {
	s := &mediaServer{w: w, reqs: make(chan mediaJob, mediaQueue), shown: map[mediaKey]agentchat.File{}}
	go func() {
		for j := range s.reqs {
			if writeFrame(s.w, wMediaChunk, j.answer(&s.embedded)) != nil {
				continue // the connection is going: close ends this
			}
		}
	}()
	return s
}

func (s *mediaServer) close() { close(s.reqs) }

// show records the files of the entries sent to the phone. Those of entries
// gone from the chat stay: a download may be under way.
func (s *mediaServer) show(entries []agentchat.Entry) {
	for _, e := range entries {
		if e.Media == nil {
			continue
		}
		for i, f := range e.Media.Files {
			s.shown[mediaKey{e.ID, i}] = f
		}
	}
}

// ask queues a request. One past the queue is dropped: only a phone that
// ignores its own window sends it.
func (s *mediaServer) ask(m MediaMsg) {
	f, ok := s.shown[mediaKey{m.Entry, m.File}]
	select {
	case s.reqs <- mediaJob{m, f, ok}:
	default:
	}
}

var (
	errMediaGone = errors.New("gone")
	errMediaBig  = errors.New("too big")
)

func (j mediaJob) answer(cache *embedCache) MediaChunkMsg {
	out := MediaChunkMsg{Req: j.msg.Req, Offset: j.msg.Offset, Type: j.file.Type}
	if !j.known {
		out.Error = "not shown"
		return out
	}
	read := j.read
	if j.file.In != (agentchat.Embed{}) {
		read = func(out *MediaChunkMsg) error { return j.readEmbedded(cache, out) }
	}
	err := read(&out)
	switch {
	case err == nil:
	case errors.Is(err, errMediaBig):
		out.Error = "too big"
	case errors.Is(err, errMediaGone), errors.Is(err, agentchat.ErrNoImage), errors.Is(err, os.ErrNotExist):
		out.Error = "gone"
	default:
		out.Error = "failed"
	}
	return out
}

// readEmbedded is read for an image inside a transcript. The transcript grows
// meanwhile: the image's place is its version.
func (j mediaJob) readEmbedded(cache *embedCache, out *MediaChunkMsg) error {
	data, err := cache.get(j.file)
	if err != nil {
		return err
	}
	out.Ver = fmt.Sprintf("%x-%x-%x", j.file.In.Line, j.file.In.N, len(data))
	if j.msg.Preview && len(data) > maxImagePayload {
		p, err := previews.get(j.file.Path, out.Ver, func() ([]byte, error) { return makePreview(bytes.NewReader(data)) })
		if err != nil {
			return err
		}
		out.Type = p.typ
		data = p.data
	}
	return readChunk(bytes.NewReader(data), int64(len(data)), out)
}

func (j mediaJob) read(out *MediaChunkMsg) error {
	// Before opening: a pipe would block.
	st, err := os.Stat(j.file.Path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errMediaGone
	}
	out.Ver = fmt.Sprintf("%x-%x", st.ModTime().UnixNano(), st.Size())
	if j.msg.Preview && st.Size() > maxImagePayload {
		p, err := previews.get(j.file.Path, out.Ver, func() ([]byte, error) { return filePreview(j.file.Path, st) })
		if err != nil {
			return err
		}
		out.Type = p.typ
		return readChunk(bytes.NewReader(p.data), int64(len(p.data)), out)
	}
	if st.Size() > mediaMax {
		return errMediaBig
	}
	f, err := os.Open(j.file.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	return readChunk(f, st.Size(), out)
}

func readChunk(r io.ReaderAt, size int64, out *MediaChunkMsg) error {
	out.Size = size
	if out.Offset < 0 || out.Offset > size {
		return errors.New("offset out of the file")
	}
	b := make([]byte, min(mediaChunk, size-out.Offset))
	if _, err := io.ReadFull(io.NewSectionReader(r, out.Offset, int64(len(b))), b); err != nil {
		return err
	}
	out.Data = b
	return nil
}

// previewCache keeps the last previews made, for all phones: each is asked
// for piece by piece.
type previewCache struct {
	mu   sync.Mutex
	list []*preview // most recent last
}

type preview struct {
	path, ver, typ string
	data           []byte
	err            error
}

var previews previewCache

// get makes one preview at a time: a decoded image is large. A failure is
// kept as well.
func (c *previewCache) get(path, ver string, draw func() ([]byte, error)) (*preview, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, p := range c.list {
		if p.path == path && p.ver == ver {
			c.list = append(append(c.list[:i:i], c.list[i+1:]...), p)
			return p, p.err
		}
	}
	p := &preview{path: path, ver: ver}
	p.data, p.err = draw()
	p.typ = "image/png"
	if bytes.HasPrefix(p.data, []byte{0xff, 0xd8}) {
		p.typ = "image/jpeg"
	}
	c.list = append(c.list, p)
	if len(c.list) > maxPreviews {
		c.list = c.list[1:]
	}
	return p, p.err
}

func filePreview(path string, st os.FileInfo) ([]byte, error) {
	if st.Size() > mediaMax {
		return nil, errMediaBig
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return makePreview(f)
}

func makePreview(f io.ReadSeeker) (data []byte, err error) {
	defer func() {
		if recover() != nil { // odd data
			data, err = nil, errImageData
		}
	}()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImagePixels/cfg.Height {
		return nil, errImageData
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	raw, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	data, _, _, err = encodeForPhone(raw, isImageOpaque(raw, 0))
	return data, err
}
