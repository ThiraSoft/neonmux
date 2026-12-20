package ui

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	"github.com/ThiraSoft/neonmux/internal/voice"
)

func monoPCM(samples ...int16) []byte {
	var b []byte
	for _, s := range samples {
		b = binary.LittleEndian.AppendUint16(b, uint16(s))
	}
	return b
}

// The speech is resampled the same whether it comes whole or in pieces,
// pieces of an odd length included, and comes out as stereo.
func TestResamplerPieces(t *testing.T) {
	in := make([]int16, 2400)
	for i := range in {
		in[i] = int16(i * 10)
	}
	pcm := monoPCM(in...)
	whole := (&resampler{in: 24000, out: sampleRate}).stereo(pcm)
	if got, want := len(whole)/4, 2400*sampleRate/24000; got < want-1 || got > want+1 {
		t.Fatalf("%d frames, want about %d", got, want)
	}
	r := newResampler(24000, sampleRate)
	var pieces []byte
	for _, n := range []int{1, 2, 7, 960, 1000} {
		pieces = append(pieces, r.stereo(pcm[:n])...)
		pcm = pcm[n:]
	}
	pieces = append(pieces, r.stereo(pcm)...)
	if !bytes.Equal(pieces, whole) {
		t.Fatalf("pieces give %d bytes, whole %d", len(pieces), len(whole))
	}
	for i := 0; i < len(whole); i += 4 {
		if !bytes.Equal(whole[i:i+2], whole[i+2:i+4]) {
			t.Fatalf("frame %d: left and right differ", i/4)
		}
	}
}

// The mixer reads every player in one loop: the stream never blocks.
func TestPCMStreamNeverBlocks(t *testing.T) {
	s := &pcmStream{}
	buf := make([]byte, 8)
	if n, err := s.Read(buf); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	s.write(make([]byte, 12))
	if n, err := s.Read(buf[:6]); n != 4 || err != nil {
		t.Fatal(n, err) // whole frames only
	}
	s.close()
	if n, _ := s.Read(buf); n != 8 {
		t.Fatal(n)
	}
	if _, err := s.Read(buf); err != io.EOF {
		t.Fatal(err)
	}
}

// A pane follows its own backend's foreground program and process group.
func TestPaneHost(t *testing.T) {
	var h voice.Host = paneHost{idleSession{}}
	if h.Foreground("x") != "" || h.ForegroundPid("x") != 0 {
		t.Fatal("idle session has a foreground program")
	}
}
