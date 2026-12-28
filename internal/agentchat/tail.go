package agentchat

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

type chatTail struct {
	path      string // its transcript, "" until it is found
	offset    int64  // byte offset of the end of the last complete line parsed
	bytesRead int64  // bytes read from that transcript so far

	list []Entry // the last Max entries, oldest first
}

// readNew parses the lines appended since the last complete line and says
// whether the entry list changed. A transcript not written yet is an empty
// conversation. A transcript grows to megabytes while only
// its end is shown, so the first read starts at most tailMax bytes before
// the end; a partial line there is dropped up to its newline.
func (c *chatTail) readNew(parse func([]byte, int64) bool) (bool, error) {
	if c.path == "" {
		return false, nil
	}
	st, err := os.Stat(c.path)
	if err != nil {
		return false, fmt.Errorf("transcript: %w", err)
	}
	size := st.Size()

	start := c.offset
	tailSkip := false
	switch {
	case c.offset == 0 && size > tailMax:
		start = size - tailMax
		tailSkip = true
	case c.offset > size:
		// Truncated or rewritten from scratch: read it all again.
		c.offset, c.list = 0, nil
		start = 0
	}

	if start == size {
		return false, nil
	}
	data, err := readAt(c.path, start, size-start)
	if err != nil {
		return false, err
	}
	c.bytesRead += int64(len(data))

	pos := start // absolute position in the file of data[0]

	if tailSkip {
		// The tail cut the first line in two: it is not a line.
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return false, nil // nothing complete in the whole tail
		}
		data = data[i+1:]
		pos += int64(i + 1)
	}

	// The last line may be half written: it is read again once complete.
	i := bytes.LastIndexByte(data, '\n')
	if i < 0 {
		return false, nil
	}
	data = data[:i+1]
	c.offset = pos + int64(i+1)

	var added bool
	for len(data) > 0 {
		line := data
		if j := bytes.IndexByte(line, '\n'); j >= 0 {
			line, data = line[:j], line[j+1:]
		} else {
			data = nil
		}
		added = parse(line, pos) || added
		pos += int64(len(line) + 1)
	}
	return added, nil
}

// readAt returns the bytes of path from off up to n. A short read is not an
// error: the file may be appended to while it is read.
func readAt(path string, off, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, n))
	if err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	return data, nil
}

// add keeps e as the last entry, at most Max of them: the phone shows the
// end of the conversation. An assistant message gets the files it links to.
func (c *chatTail) add(e Entry) {
	if e.Role == "assistant" && e.Media == nil {
		e.Media = linkedFiles(e.Text)
	}
	c.list = append(c.list, e)
	if over := len(c.list) - Max; over > 0 {
		c.list = c.list[over:]
	}
}
