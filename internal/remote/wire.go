package remote

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
)

const (
	wHello          uint8 = 1
	wPair           uint8 = 2
	wAuth           uint8 = 3
	wResume         uint8 = 4
	wList           uint8 = 5
	wWatch          uint8 = 6
	wSize           uint8 = 7
	wScroll         uint8 = 8
	wText           uint8 = 9
	wKeys           uint8 = 10
	wUnwatch        uint8 = 11
	wChallenge      uint8 = 12
	wPairCode       uint8 = 13
	wAuthed         uint8 = 14
	wSessions       uint8 = 15
	wTheme          uint8 = 16
	wFrame          uint8 = 17
	wExited         uint8 = 18
	wError          uint8 = 19
	wWheel          uint8 = 20
	wSetTheme       uint8 = 21
	wNewTerm        uint8 = 22
	wNewTermDone    uint8 = 23
	wPushSub        uint8 = 24
	wImage          uint8 = 25
	wSchedule       uint8 = 26
	wScheduleDone   uint8 = 27
	wScheduleList   uint8 = 28
	wScheduleJobs   uint8 = 29
	wScheduleCancel uint8 = 30
	wLimitQuery     uint8 = 31
	wLimit          uint8 = 32
	wBottom         uint8 = 33
	wReading        uint8 = 34 // phone -> daemon: start or stop following a pane's chat
	wChat           uint8 = 35 // daemon -> phone: the chat of the followed pane
	wVoice          uint8 = 36 // phone -> daemon: car mode on or off for a pane, or skip a sentence
	wRecord         uint8 = 37 // phone -> daemon: a piece of a recording (WAV), or its cancel
	wAudio          uint8 = 38 // daemon -> phone: speech to play
	wVoiceStop      uint8 = 39 // daemon -> phone: stop playing, drop what is queued
	wVoiceStatus    uint8 = 40 // daemon -> phone: the line under the microphone
	wVoicePick      uint8 = 41 // both ways: the machine's voice, usual or light
	wMedia          uint8 = 42 // phone -> daemon: a piece of a file of the chat
	wMediaChunk     uint8 = 43 // daemon -> phone: that piece
)

// wireProto is the protocol version sent in Challenge and version.json.
const wireProto = 1

const maxPayloadSize = 1024 * 1024 // 1 MiB

// preAuthMaxPayload caps the frames read before authentication: Hello,
// Auth, Resume and Pair are a few KiB at most.
const preAuthMaxPayload = 64 << 10

type b64Bytes []byte

func (b b64Bytes) MarshalJSON() ([]byte, error) {
	if b == nil {
		return json.Marshal("")
	}
	return json.Marshal(base64.RawURLEncoding.EncodeToString(b))
}

func (b *b64Bytes) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s == "" {
		*b = nil
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		raw, err = base64.StdEncoding.DecodeString(s)
		if err != nil {
			return err
		}
	}
	*b = raw
	return nil
}

type HelloMsg struct {
	Proto int `json:"proto"`
}

type RegistrationWire struct {
	CredID     b64Bytes `json:"cred_id"`
	PubKey     b64Bytes `json:"pub_key"`
	AuthData   b64Bytes `json:"auth_data"`
	ClientData b64Bytes `json:"client_data"`
	Name       string   `json:"name"`
}

func (rw RegistrationWire) toRegistration() Registration {
	return Registration{
		CredID:     rw.CredID,
		PubKey:     rw.PubKey,
		AuthData:   rw.AuthData,
		ClientData: rw.ClientData,
		Name:       rw.Name,
	}
}

type PairMsg struct {
	Token      b64Bytes         `json:"token"`
	Reg        RegistrationWire `json:"reg"`
	SessionPub b64Bytes         `json:"session_pub"`
}

type AssertionWire struct {
	CredID     b64Bytes `json:"cred_id"`
	AuthData   b64Bytes `json:"auth_data"`
	ClientData b64Bytes `json:"client_data"`
	Sig        b64Bytes `json:"sig"`
}

func (aw AssertionWire) toAssertion() Assertion {
	return Assertion{
		CredID:     aw.CredID,
		AuthData:   aw.AuthData,
		ClientData: aw.ClientData,
		Sig:        aw.Sig,
	}
}

type AuthMsg struct {
	Assertion  AssertionWire `json:"assertion"`
	SessionPub b64Bytes      `json:"session_pub"`
}

type ResumeMsg struct {
	ID    string   `json:"id"`
	Sig   b64Bytes `json:"sig"`
	Nonce b64Bytes `json:"nonce,omitempty"` // the Challenge nonce signed; empty: this connection's
}

// WatchMsg selects a terminal. Peek only shows it: it keeps its owner and its
// size until a Watch without Peek or an input takes it.
type WatchMsg struct {
	Key  string `json:"key"`
	Peek bool   `json:"peek,omitempty"`
}

type SizeMsg struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
	CW   int `json:"cw,omitempty"`
	CH   int `json:"ch,omitempty"`
}

type ScrollMsg struct {
	Offset int `json:"offset"`
}

// WheelMsg is the phone's scroll gesture over a full-screen program (the
// frame said Alt or Mouse): Steps wheel notches, positive toward the
// history, over cell X, Y.
type WheelMsg struct {
	Steps int `json:"steps"`
	X     int `json:"x"`
	Y     int `json:"y"`
}

// BottomMsg brings the watched terminal back to its last line: the history
// offset to 0, or a full-screen program scrolled back down. Steps is how
// many wheel notches toward the history the phone sent it since it was last
// at the bottom.
type BottomMsg struct {
	Steps int `json:"steps"`
}

// ReadingMsg asks the daemon to follow the conversation of Pane's agent: on
// true starts (and replaces what it followed), off stops.
type ReadingMsg struct {
	Pane string `json:"pane"`
	On   bool   `json:"on"`
}

// ChatMsg carries the entries of the pane being read, oldest first, or why
// there are none: Entries is empty, never null, in both cases.
type ChatMsg struct {
	Pane    string            `json:"pane"`
	Entries []agentchat.Entry `json:"entries"`
	Error   string            `json:"error,omitempty"`
	Usage   *agentchat.Usage  `json:"usage,omitempty"` // what the agent told of its limits
	// UsageSetup: Claude Code tells its usage only once `neonmux status-line
	// install` was run on the machine, and it was not.
	UsageSetup bool `json:"usage_setup,omitempty"`
}

// MediaMsg asks for a piece of a file the chat shows: file File of entry
// Entry, from Offset. Preview takes an image light enough to show at once in
// place of the file. Req is the phone's own number for the download.
type MediaMsg struct {
	Req     uint32 `json:"req"`
	Entry   string `json:"entry"`
	File    int    `json:"file"`
	Offset  int64  `json:"offset"`
	Preview bool   `json:"preview,omitempty"`
}

// MediaChunkMsg answers it, or says why not in Error: "gone" (not on the
// machine any more), "too big", "not shown" (the chat has no such file) or
// "failed". Size is of the whole; Ver changes with the file, so that a phone
// never puts pieces of two versions together.
type MediaChunkMsg struct {
	Req    uint32   `json:"req"`
	Offset int64    `json:"offset"`
	Size   int64    `json:"size"`
	Type   string   `json:"type,omitempty"`
	Ver    string   `json:"ver,omitempty"`
	Data   b64Bytes `json:"data"`
	Error  string   `json:"error,omitempty"`
}

// VoiceMsg turns the car mode of the phone on (or moves it to Pane) or off;
// Skip passes the sentence being said.
type VoiceMsg struct {
	Pane string `json:"pane"`
	On   bool   `json:"on"`
	Skip bool   `json:"skip,omitempty"`
	Stop bool   `json:"stop,omitempty"` // stop the answer being said, and the rest of it
}

// RecordMsg is piece Seq (from 0) of recording ID, a WAV file; Last ends it
// and Cancel drops it. Live on piece 0 makes it a live recording: the pieces
// are raw 16-bit mono PCM at 24 kHz, sent as the user speaks, and the daemon
// answers partial statuses while they come. Again marks one kept by the phone
// while it had no network, sent whole: no partials, and what is being said goes
// on. Ref names the message across connections. Ask, with no audio, asks what
// became of it: the answer is that of the recording, or "need" when its audio
// did not all come.
type RecordMsg struct {
	ID     uint32   `json:"id"`
	Seq    int      `json:"seq"`
	Data   b64Bytes `json:"data,omitempty"`
	Last   bool     `json:"last,omitempty"`
	Cancel bool     `json:"cancel,omitempty"`
	Live   bool     `json:"live,omitempty"`
	Again  bool     `json:"again,omitempty"`
	Ref    string   `json:"ref,omitempty"`
	Ask    bool     `json:"ask,omitempty"`
}

// AudioMsg is a piece of speech for the phone in car mode: 16-bit mono PCM
// at Rate. Seq numbers the sentence; End closes it (Data may be empty).
type AudioMsg struct {
	Seq  uint32   `json:"seq"`
	Rate int      `json:"rate"`
	Data b64Bytes `json:"data"`
	End  bool     `json:"end"`
}

// VoiceStopMsg tells the phone to stop playing and drop what it has, and
// any piece of sentence Seq still on the way.
type VoiceStopMsg struct {
	Seq uint32 `json:"seq"`
}

// VoiceStatusMsg is the status line under the phone's microphone: partial
// (Text is what is understood so far of a live recording), heard (Text is
// what was understood), empty, down (no voice service), nohook, or blocked
// (understood, not typed: the agent waits on a menu).
type VoiceStatusMsg struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	// The recording it is about, and with partial the milliseconds of its
	// sound heard since the last word.
	ID      uint32 `json:"id,omitempty"`
	Silence int    `json:"silence,omitempty"`
	// The TextMsg.ID it is about: typed, or blocked.
	Ref string `json:"ref,omitempty"`
}

// NewTermDoneMsg answers NewTerm (empty payload) with the new session,
// already in the Sessions list sent just before.
type NewTermDoneMsg struct {
	Key string `json:"key"`
}

// TextMsg types Text. With an ID, it is typed once however many times it comes
// (the phone sends it again when the connection dropped before the answer), and
// a VoiceStatus "typed" with that Ref says it is done.
type TextMsg struct {
	Text  string `json:"text"`
	Enter bool   `json:"enter"`
	ID    string `json:"id,omitempty"`
}

type KeysMsg struct {
	Names []string `json:"names"`
}

// ScheduleMsg asks to type Text into Pane (the watched one if empty) at At:
// "+5m", "17:21" (the machine's time) or an RFC 3339 time.
type ScheduleMsg struct {
	Pane string `json:"pane,omitempty"`
	At   string `json:"at"`
	Text string `json:"text"`
}

// ScheduleDoneMsg answers a Schedule or a ScheduleCancel.
type ScheduleDoneMsg struct {
	ID        string `json:"id,omitempty"`
	Pane      string `json:"pane,omitempty"`
	RunAt     string `json:"run_at,omitempty"`
	Desc      string `json:"desc,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ScheduleJob is a command to come. RunAt is the machine's clock time as
// people read it; InSec, the seconds left when it was sent, lets the phone
// count down without trusting its own clock.
type ScheduleJob struct {
	ID       string `json:"id"`
	Pane     string `json:"pane"`
	PaneName string `json:"pane_name,omitempty"`
	RunAt    string `json:"run_at"`
	InSec    int64  `json:"in_sec"`
	Desc     string `json:"desc"`
}

type ScheduleListMsg struct {
	Pane string `json:"pane,omitempty"`
}

// ScheduleJobsMsg lists every job to come, the next one first; the phone
// sorts out those of the pane it watches.
type ScheduleJobsMsg struct {
	Jobs []ScheduleJob `json:"jobs"`
}

type ScheduleCancelMsg struct {
	ID string `json:"id"`
}

// LimitQueryMsg asks whether Pane shows a usage limit.
type LimitQueryMsg struct {
	Pane string `json:"pane"`
}

// LimitMsg answers it. ResumeISO is the time to send back in a Schedule,
// so the phone's time zone never gets in the way.
type LimitMsg struct {
	Pane      string `json:"pane"`
	Found     bool   `json:"found"`
	App       string `json:"app,omitempty"`
	RawTime   string `json:"raw_time,omitempty"`
	ResetAt   string `json:"reset_at,omitempty"`
	ResumeAt  string `json:"resume_at,omitempty"`
	ResumeISO string `json:"resume_iso,omitempty"`
	Command   string `json:"command,omitempty"`
	Message   string `json:"message,omitempty"`
}

type ChallengeMsg struct {
	Proto int      `json:"proto"`
	Nonce b64Bytes `json:"nonce"`
}

type PairCodeMsg struct {
	Code string `json:"code"`
}

type AuthedMsg struct {
	DeviceID string      `json:"device_id"`
	ResumeID string      `json:"resume_id"`
	Hashes   []CertHash  `json:"hashes"`
	Addrs    []string    `json:"addrs,omitempty"` // where the machine listens now
	Themes   []ThemeInfo `json:"themes"`          // what SetTheme accepts
	Push     bool        `json:"push"`            // the machine takes PushSub
	Once     bool        `json:"once"`            // the machine answers TextMsg.ID
	// Voice is the machine's voice now, when it has several; nil otherwise.
	Voice *VoicePickMsg `json:"voice,omitempty"`
}

// VoicePickMsg chooses the voice called Label, for the whole machine; the
// daemon answers with the voice it now has, and the Labels of them all. Light
// is for an app older than the labels: another voice than the first.
type VoicePickMsg struct {
	Light  bool     `json:"light"`
	Label  string   `json:"label,omitempty"`
	Labels []string `json:"labels,omitempty"`
	// STT and STTs are the same for the transcription model. A message with
	// STT chooses that one alone.
	STT  string   `json:"stt,omitempty"`
	STTs []string `json:"stts,omitempty"`
}

// ThemeInfo names one of neonmux's themes for the phone's picker.
type ThemeInfo struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// SetThemeMsg picks the connection's theme: a ThemeInfo name, or "" to
// follow the desktop's.
type SetThemeMsg struct {
	Name string `json:"name"`
}

type SessionsMsg struct {
	List []SessionInfo `json:"list"`
}

type ThemeMsg struct {
	FG     [3]uint8 `json:"fg"`
	BG     [3]uint8 `json:"bg"`
	Cursor [3]uint8 `json:"cursor"`
	// The rest is for the phone's interface.
	Accent  [3]uint8     `json:"accent"`
	Accent2 [3]uint8     `json:"accent2"`
	Ansi    [16][3]uint8 `json:"ansi"`
}

func themeMsg(p Palette) ThemeMsg {
	tm := ThemeMsg{FG: p.FG, BG: p.BG, Cursor: p.Cursor, Accent: p.Accent, Accent2: p.Accent2}
	copy(tm.Ansi[:], p.P[:16])
	return tm
}

type FrameLine struct {
	Y    int
	Runs []Run
}

func (fl FrameLine) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{fl.Y, fl.Runs})
}

func (fl *FrameLine) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != 2 {
		return errors.New("invalid frame line array length")
	}
	if err := json.Unmarshal(raw[0], &fl.Y); err != nil {
		return err
	}
	return json.Unmarshal(raw[1], &fl.Runs)
}

func (r Run) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{r.Text, r.FG, r.BG, r.Attr})
}

func (r *Run) UnmarshalJSON(data []byte) error {
	var arr []any
	if err := json.Unmarshal(data, &arr); err != nil {
		return err
	}
	if len(arr) != 4 {
		return errors.New("invalid run array length")
	}
	text, ok := arr[0].(string)
	if !ok {
		return errors.New("invalid run text")
	}
	fg, ok := arr[1].(float64)
	if !ok {
		return errors.New("invalid run fg")
	}
	bg, ok := arr[2].(float64)
	if !ok {
		return errors.New("invalid run bg")
	}
	attr, ok := arr[3].(float64)
	if !ok {
		return errors.New("invalid run attr")
	}
	r.Text = text
	r.FG = int32(fg)
	r.BG = int32(bg)
	r.Attr = uint8(attr)
	return nil
}

// ImgRect is an image drawn over the grid: X, Y, W, H in cells of the view,
// SX, SY, SW, SH the part of the image shown, in pixels of the image at its
// reference size (imageRefSize, ImageMsg.W x H). On the wire, an array
// [id, gen, x, y, w, h, sx, sy, sw, sh] like Run.
type ImgRect struct {
	ID  uint32
	Gen uint64
	X   float64
	Y   float64
	W   float64
	H   float64
	SX  int
	SY  int
	SW  int
	SH  int
}

func (ir ImgRect) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{ir.ID, ir.Gen, ir.X, ir.Y, ir.W, ir.H, ir.SX, ir.SY, ir.SW, ir.SH})
}

func (ir *ImgRect) UnmarshalJSON(data []byte) error {
	var a []float64
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	if len(a) != 10 {
		return errors.New("invalid imgrect array length")
	}
	*ir = ImgRect{ID: uint32(a[0]), Gen: uint64(a[1]), X: a[2], Y: a[3], W: a[4], H: a[5],
		SX: int(a[6]), SY: int(a[7]), SW: int(a[8]), SH: int(a[9])}
	return nil
}

// ImageMsg carries an image of session Key, sent after the first frame
// that shows it, and again only once the phone dropped it (phoneLRU). W x H
// is its reference size, the one the ImgRect sources refer to; Data (JPEG
// or PNG, at most maxImagePayload bytes) may be smaller, the phone scales
// the sources by its real size. View changes each time the daemon starts
// over for this phone (Watch, Unwatch, Exited): the phone does the same.
type ImageMsg struct {
	Key  string   `json:"key"`
	View int      `json:"view"`
	ID   uint32   `json:"id"`
	Gen  uint64   `json:"gen"`
	W    int      `json:"w"`
	H    int      `json:"h"`
	Data b64Bytes `json:"data"`
}

type FrameMsg struct {
	Cols   int         `json:"cols"`
	Rows   int         `json:"rows"`
	Offset int         `json:"offset"`
	Hist   int         `json:"hist"`
	CX     int         `json:"cx"`
	CY     int         `json:"cy"`
	Cursor bool        `json:"cursor"`
	Full   bool        `json:"full"`
	Alt    bool        `json:"alt,omitempty"`   // alternate screen
	Mouse  bool        `json:"mouse,omitempty"` // the program tracks the mouse
	Lines  []FrameLine `json:"lines"`
	Imgs   []ImgRect   `json:"imgs,omitempty"`
}

type ErrorMsg struct {
	Msg string `json:"msg"`
	Min int    `json:"min,omitempty"`
	Max int    `json:"max,omitempty"`
}

// errPayloadTooBig is writeFrame's refusal of a payload over
// maxPayloadSize: nothing is written, the stream stays usable.
var errPayloadTooBig = errors.New("payload exceeds 1 MiB limit")

func writeFrame(w io.Writer, typ uint8, payload any) error {
	var payloadBytes []byte
	if payload != nil {
		if b, ok := payload.([]byte); ok {
			payloadBytes = b
		} else {
			var err error
			payloadBytes, err = json.Marshal(payload)
			if err != nil {
				return err
			}
		}
	}
	if len(payloadBytes) > maxPayloadSize {
		return errPayloadTooBig
	}
	buf := make([]byte, 5+len(payloadBytes))
	buf[0] = typ
	binary.LittleEndian.PutUint32(buf[1:5], uint32(len(payloadBytes)))
	copy(buf[5:], payloadBytes)
	_, err := w.Write(buf)
	return err
}

func readFrame(r io.Reader) (uint8, []byte, error) {
	return readFrameMax(r, func() uint32 { return maxPayloadSize })
}

// readFrameMax reads a frame whose payload may not exceed limit() bytes,
// asked once the header is in: the limit may change while it waits.
func readFrameMax(r io.Reader, limit func() uint32) (uint8, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	typ := header[0]
	length := binary.LittleEndian.Uint32(header[1:5])
	if length > limit() {
		return typ, nil, errors.New("payload length exceeds the frame limit")
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return typ, nil, err
	}
	return typ, payload, nil
}
