package agentchat

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"slices"
)

type chatTail struct {
	path      string // its transcript, "" until it is found
	offset    int64  // byte offset of the end of the last complete line parsed
	bytesRead int64  // bytes read from that transcript so far

	list []Entry // the last entries (see add), oldest first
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
	f, err := os.Open(c.path)
	if err != nil {
		return false, fmt.Errorf("transcript: %w", err)
	}
	defer f.Close()
	// Line by line: megabytes of tool results go by without being kept.
	r := bufio.NewReaderSize(io.NewSectionReader(f, start, size-start), 256<<10)
	pos := start // absolute position in the file of the next line
	var added bool
	for {
		line, err := r.ReadBytes('\n')
		c.bytesRead += int64(len(line))
		if err == io.EOF {
			// The last line may be half written: it is read again once
			// complete.
			return added, nil
		}
		if err != nil {
			return added, fmt.Errorf("transcript: %w", err)
		}
		// The tail cut its first line in two: it is not a line.
		if !tailSkip {
			added = parse(line[:len(line)-1], pos) || added
		}
		tailSkip = false
		pos += int64(len(line))
		c.offset = pos
	}
}

// add keeps e as the last entry. The phone shows the end of the conversation:
// the last Max messages and files, and the last maxTools tool calls among
// them, so that an agent at work does not push out what was said. An assistant message gets the files it links to.
func (c *chatTail) add(e Entry) {
	if e.Role == "assistant" && e.Media == nil {
		e.Media = linkedFiles(e.Text)
	}
	c.list = append(c.list, e)
	tools := 0
	for _, e := range c.list {
		if e.Role == "tool" {
			tools++
		}
	}
	if len(c.list)-tools > Max {
		// The oldest message goes, with the tool calls before it.
		i := slices.IndexFunc(c.list, func(e Entry) bool { return e.Role != "tool" })
		c.list = c.list[i+1:]
	}
	if tools > maxTools {
		if i := slices.IndexFunc(c.list, func(e Entry) bool { return e.Role == "tool" }); i >= 0 {
			// A new list: the phone's connection may still hold this one.
			c.list = slices.Concat(c.list[:i], c.list[i+1:])
		}
	}
}
