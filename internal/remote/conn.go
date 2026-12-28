package remote

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
	"github.com/ThiraSoft/neonmux/internal/keys"
	"github.com/ThiraSoft/neonmux/internal/voice"
	"github.com/ThiraSoft/neonmux/internal/voicehook"
	"github.com/ThiraSoft/neonmux/vt"
)

type Remote struct {
	certs   *Certs
	devices *Devices
	resumes *Resumes
	name    string
	host    Host

	// chatDirs are where the conversation of a pane's agent is read from.
	chatDirs agentchat.Dirs

	pairMu      sync.Mutex
	pairing     *Pairing
	pairWait    bool // a phone sent Pair, the desktop has not answered
	pairDecide  bool // the desktop answered, serveConn is carrying it out
	pairingCh   chan bool
	pairCode    string // SAS code once a phone sent Pair
	pairPayload string // QR payload of the open pairing

	pairDecided func() // tests: called once the desktop decided, before the outcome

	authTimeout time.Duration // handshake deadline, 60 s when zero (tests shorten it)
	nonces      nonceStore    // Challenge nonces still good for one signature
	newTerms    newTerms      // terminals opened by phones (NewTerm), per device

	// voice is the car mode state, by device (voice.go); followers are the
	// phones in car mode, by device (internal/voice), voiceSvc the voice
	// service (nil: none configured).
	voice      *voiceRegistry
	typed      typedTexts // texts typed lately, by their ID
	jobs       voiceJobs  // messages said lately, by their Ref
	voiceMu    sync.Mutex
	followers  map[string]*voice.Follower
	voiceSvc   voice.Service
	voiceEvery time.Duration // poll of a follower, voice.PollEvery when zero

	push       *pushStore
	pushClient *http.Client
	pushEvery  time.Duration
	pushHostOK func(host string) bool // which push services are accepted

	life // lifecycle state, see remote.go
}

// connOutcome is how a connection handler ended its handshake.
type connOutcome int

const (
	outcomeRefused connOutcome = iota // ended before authentication
	outcomeOK                         // authenticated
	outcomeBusy                       // authenticated, but too many connections
)

type connResult struct {
	outcome  connOutcome
	deviceID string
	reason   string // why a refused handshake ended, for the log: timeout, auth, pair, proto, closed
}

func (r *Remote) openPairing(now time.Time) *Pairing {
	r.pairMu.Lock()
	defer r.pairMu.Unlock()
	r.pairing = NewPairing(now)
	r.pairWait = false
	r.pairDecide = false
	r.pairingCh = make(chan bool, 1)
	return r.pairing
}

func (r *Remote) decidePairing(accept bool) bool {
	r.pairMu.Lock()
	defer r.pairMu.Unlock()
	if !r.pairWait || r.pairingCh == nil {
		return false
	}
	r.pairWait = false
	r.pairDecide = true
	select {
	case r.pairingCh <- accept:
		return true
	default:
		return false
	}
}

type connWatcher struct {
	mu       sync.Mutex
	cols     int
	rows     int
	cw       int
	ch       int
	changeCh chan struct{}
	exitCh   chan struct{}
}

func (w *connWatcher) Changed() {
	select {
	case w.changeCh <- struct{}{}:
	default:
	}
}

func (w *connWatcher) Exited() {
	select {
	case w.exitCh <- struct{}{}:
	default:
	}
}

func (w *connWatcher) Size() (cols, rows int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cols, w.rows
}

func (w *connWatcher) CellPx() (wPx, hPx int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cw, w.ch
}

func (w *connWatcher) setSize(cols, rows int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cols = cols
	w.rows = rows
}

// setCellPx keeps the phone's cell size in pixels, 0 when unknown, at
// most maxCellPx.
func (w *connWatcher) setCellPx(cw, ch int) {
	clamp := func(v int) int { return min(max(v, 0), maxCellPx) }
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cw, w.ch = clamp(cw), clamp(ch)
}

var allowedKeyNames = map[string]bool{
	"escape":    true,
	"tab":       true,
	"up":        true,
	"down":      true,
	"left":      true,
	"right":     true,
	"enter":     true,
	"backspace": true,
	"pageup":    true,
	"pagedown":  true,
	"home":      true,
	"end":       true,
}

func isValidKeyName(name string) bool {
	ctrlOrAlt := false
	for {
		if rest, ok := strings.CutPrefix(name, "shift+"); ok {
			name = rest
			continue
		}
		rest, ok := strings.CutPrefix(name, "ctrl+")
		if !ok {
			rest, ok = strings.CutPrefix(name, "alt+")
		}
		if !ok {
			break
		}
		name, ctrlOrAlt = rest, true
	}
	if allowedKeyNames[name] {
		return true
	}
	// A letter or a digit only with ctrl or alt: alone it is text, and text
	// has its own message.
	return ctrlOrAlt && len(name) == 1 && (name[0] >= 'a' && name[0] <= 'z' || name[0] >= '0' && name[0] <= '9')
}

// enterGap separates a text from the return that follows it. A program that
// reads both at once can take the return for a new line of what it thinks is
// a paste: Claude Code does that with a long text, and then does not send it.
// 150 ms is enough for it, up to texts of 12 kB.
const enterGap = 150 * time.Millisecond

// encodeText is what a text from the phone sends to the terminal. It may be
// a paste from anywhere: no escape sequence goes through, the phone's keys
// have their own message (Keys).
func encodeText(text string, modes vt.Mode, pasteLine bool) []byte {
	payload := keys.StripEscapes(text)
	if modes&vt.ModeBracketedPaste == 0 {
		payload = strings.ReplaceAll(payload, "\n", "\r")
	} else if payload != "" && (pasteLine || strings.Contains(payload, "\n")) {
		payload = "\x1b[200~" + payload + "\x1b[201~"
	}
	return []byte(payload)
}

// frameMsg is the Frame of screen carrying lines.
func frameMsg(screen Screen, full bool, lines []FrameLine) FrameMsg {
	return FrameMsg{
		Cols:   screen.Cols,
		Rows:   screen.Rows,
		Offset: screen.Offset,
		Hist:   screen.Hist,
		CX:     screen.CX,
		CY:     screen.CY,
		Cursor: screen.CursorVis,
		Full:   full,
		Alt:    screen.Alt,
		Mouse:  screen.Mouse,
		Lines:  lines,
		Imgs:   screen.Imgs,
	}
}

// maxWheelSteps caps the wheel notches of one Wheel message.
const maxWheelSteps = 10

// maxBottomSteps caps the wheel notches one Bottom sends to a program that
// is not Claude Code; bottomMargin is added to what the phone counted, for
// the lines the program printed since.
const (
	maxBottomSteps = 500
	bottomMargin   = 20
)

// preAuthDeadline is how long a connection may take to authenticate: 60 s,
// an open pairing included. A phone slower than that to create its passkey
// sends Pair on a new connection (the nonce of the dead one is accepted
// once); a connection whose Pair token was accepted waits for the desktop
// until the pairing expires.
func (r *Remote) preAuthDeadline() time.Duration {
	if r.authTimeout == 0 {
		return 60 * time.Second
	}
	return r.authTimeout
}

// authedMsg is what a phone learns once it has proved who it is, addresses
// included: without them it keeps those of the QR code, and a machine whose
// address changed would look gone although another one still reaches it.
func (r *Remote) authedMsg(deviceID, resumeID string, now time.Time) AuthedMsg {
	r.mu.Lock()
	addrs := make([]string, 0, len(r.addrs))
	for _, ap := range r.addrs {
		addrs = append(addrs, ap.Addr().String())
	}
	r.mu.Unlock()
	return AuthedMsg{
		DeviceID: deviceID,
		ResumeID: resumeID,
		Hashes:   r.certs.Hashes(now),
		Addrs:    addrs,
		Themes:   themeList(),
		Push:     true,
		Once:     true,
		Voice:    r.voicePick(),
	}
}

// serveConn runs the wire protocol on one stream until it ends. The result
// tells the caller whether the handshake failed (rate limiting, log).
func (r *Remote) serveConn(ctx context.Context, rw io.ReadWriteCloser, origin string, peer netip.Addr) (result connResult) {
	connDone := make(chan struct{})
	defer close(connDone)

	defer rw.Close()
	// The car mode speaks from its own goroutine: one frame at a time.
	rw = &syncWriter{ReadWriteCloser: rw}

	stopAfter := context.AfterFunc(ctx, func() {
		_ = rw.Close()
	})
	defer stopAfter()

	var authedDeviceID string
	var unwatchFunc func()

	defer func() {
		if unwatchFunc != nil {
			unwatchFunc()
			unwatchFunc = nil
		}
		if authedDeviceID != "" {
			r.resumes.Disconnected(authedDeviceID, time.Now())
		}
	}()

	// Why the handshake ended, if it fails. Never put secrets here: it goes
	// to the connection log.
	reason := "closed"
	var timedOut atomic.Bool
	defer func() {
		if result.outcome == outcomeRefused {
			result.reason = reason
			if timedOut.Load() {
				result.reason = "timeout"
			}
		}
	}()

	authTimer := time.AfterFunc(r.preAuthDeadline(), func() {
		timedOut.Store(true)
		_ = rw.Close()
	})
	defer authTimer.Stop()

	type readRes struct {
		typ     uint8
		payload []byte
		err     error
	}
	// Small frames until authenticated, raised before Authed is written:
	// the phone sends nothing large before it reads Authed.
	var frameLimit atomic.Uint32
	frameLimit.Store(preAuthMaxPayload)
	frameCh := make(chan readRes, 2)
	go func() {
		defer close(frameCh)
		for {
			t, p, err := readFrameMax(rw, frameLimit.Load)
			select {
			case frameCh <- readRes{typ: t, payload: p, err: err}:
				if err != nil {
					return
				}
			case <-connDone:
				return
			}
		}
	}()

	readNext := func() (readRes, bool) {
		select {
		case res, ok := <-frameCh:
			if !ok || res.err != nil {
				return res, false
			}
			return res, true
		case <-ctx.Done():
			return readRes{err: ctx.Err()}, false
		}
	}

	// 1. Send Challenge right away
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return
	}
	r.nonces.add(nonce, time.Now())
	if err := writeFrame(rw, wChallenge, ChallengeMsg{
		Proto: wireProto,
		Nonce: nonce,
	}); err != nil {
		return
	}

	// 2. Read initial message from client
	first, ok := readNext()
	if !ok {
		return
	}
	typ, payload := first.typ, first.payload

	if typ == wHello {
		var h HelloMsg
		if err := json.Unmarshal(payload, &h); err != nil || h.Proto != 1 {
			reason = "proto"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "proto", Min: 1, Max: 1})
			return
		}
		first, ok = readNext()
		if !ok {
			return
		}
		typ, payload = first.typ, first.payload
	}

	now := time.Now()
	switch typ {
	case wAuth:
		var authMsg AuthMsg
		if err := json.Unmarshal(payload, &authMsg); err != nil {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		dev, ok := r.devices.ByCredID(authMsg.Assertion.CredID)
		if !ok || dev.Origin != origin {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		// The assertion may have been made on a connection that died
		// during Face ID: its nonce, unused, is accepted once.
		challenge, ok := r.claimNonce(challengeOf(authMsg.Assertion.ClientData), now)
		if !ok {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		if err := VerifyAssertion(authMsg.Assertion.toAssertion(), dev.PubKey, origin, challenge); err != nil {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		if o := r.markAuthed(ctx, dev.ID); o != outcomeOK {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: errorText(o)})
			return connResult{outcome: o, deviceID: dev.ID}
		}
		result = connResult{outcome: outcomeOK, deviceID: dev.ID}
		_ = r.devices.Touch(dev.ID, now)
		resumeID := r.resumes.Issue(dev.ID, authMsg.SessionPub, now)
		r.resumes.Connected(dev.ID)
		authedDeviceID = dev.ID

		frameLimit.Store(maxPayloadSize)
		if err := writeFrame(rw, wAuthed, r.authedMsg(dev.ID, resumeID, now)); err != nil {
			return
		}

	case wResume:
		var resumeMsg ResumeMsg
		if err := json.Unmarshal(payload, &resumeMsg); err != nil {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		signed := []byte(resumeMsg.Nonce)
		if len(signed) == 0 {
			signed = nonce
		}
		challenge, ok := r.claimNonce(signed, now)
		if !ok {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		devID, err := r.resumes.Verify(resumeMsg.ID, challenge, resumeMsg.Sig, now)
		if err != nil {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		devs := r.devices.List()
		var foundDev *Device
		for i := range devs {
			if devs[i].ID == devID {
				foundDev = &devs[i]
				break
			}
		}
		if foundDev == nil || foundDev.Origin != origin {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		if o := r.markAuthed(ctx, devID); o != outcomeOK {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: errorText(o)})
			return connResult{outcome: o, deviceID: devID}
		}
		result = connResult{outcome: outcomeOK, deviceID: devID}
		_ = r.devices.Touch(devID, now)
		r.resumes.Connected(devID)
		authedDeviceID = devID

		frameLimit.Store(maxPayloadSize)
		if err := writeFrame(rw, wAuthed, r.authedMsg(devID, resumeMsg.ID, now)); err != nil {
			return
		}

	case wPair:
		var pairMsg PairMsg
		if err := json.Unmarshal(payload, &pairMsg); err != nil {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		r.pairMu.Lock()
		p := r.pairing
		r.pairMu.Unlock()
		if p == nil {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		if err := p.Use(pairMsg.Token, now); err != nil {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		// The passkey may have been created on a connection that died
		// while the iOS sheet was up: its nonce, unused, is accepted once.
		regChallenge, ok := r.claimNonce(challengeOf(pairMsg.Reg.ClientData), now)
		if !ok {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		// A valid token: the desktop decision may take longer than the
		// handshake deadline, the pairing expiry bounds the wait below.
		authTimer.Stop()
		cert := r.certs.Current(now)
		if len(cert.Certificate) == 0 {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		certHash := sha256.Sum256(cert.Certificate[0])
		code := SASCode(pairMsg.Token, certHash, pairMsg.Reg.PubKey)

		r.pairMu.Lock()
		r.pairWait = true
		r.pairCode = code
		ch := r.pairingCh
		r.pairMu.Unlock()
		r.notify()

		defer func() {
			r.pairMu.Lock()
			r.pairWait = false
			r.pairDecide = false
			r.pairCode = ""
			r.pairMu.Unlock()
			r.notify()
		}()

		if err := writeFrame(rw, wPairCode, PairCodeMsg{Code: code}); err != nil {
			return
		}

		expiryDuration := time.Until(p.Expires())
		if expiryDuration < 0 {
			expiryDuration = 0
		}
		expiryTimer := time.NewTimer(expiryDuration)
		defer expiryTimer.Stop()

		var decision bool
		select {
		case accept := <-ch:
			decision = accept
			if r.pairDecided != nil {
				r.pairDecided()
			}
		case <-expiryTimer.C:
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		case <-frameCh:
			return
		case <-ctx.Done():
			return
		}

		if !decision {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}

		if !time.Now().Before(p.Expires()) {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}

		reg := pairMsg.Reg.toRegistration()
		if err := VerifyRegistration(reg, origin, regChallenge); err != nil {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}

		var rawID [16]byte
		if _, err := rand.Read(rawID[:]); err != nil {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		newDevID := hex.EncodeToString(rawID[:])

		name := strings.TrimSpace(reg.Name)
		runes := []rune(name)
		if len(runes) > 64 {
			name = string(runes[:64])
		}
		if name == "" {
			name = "phone"
		}

		dev := Device{
			ID:       newDevID,
			Name:     name,
			CredID:   reg.CredID,
			PubKey:   reg.PubKey,
			Origin:   origin,
			Added:    now,
			LastSeen: now,
		}
		if err := r.devices.Add(dev); err != nil {
			reason = "pair"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
			return
		}
		if o := r.markAuthed(ctx, dev.ID); o != outcomeOK {
			reason = "auth"
			_ = writeFrame(rw, wError, ErrorMsg{Msg: errorText(o)})
			return connResult{outcome: o, deviceID: dev.ID}
		}
		result = connResult{outcome: outcomeOK, deviceID: dev.ID}

		resumeID := r.resumes.Issue(dev.ID, pairMsg.SessionPub, now)
		r.resumes.Connected(dev.ID)
		authedDeviceID = dev.ID

		r.pairMu.Lock()
		r.pairing = nil
		r.pairWait = false
		r.pairDecide = false
		r.pairingCh = nil
		r.pairCode = ""
		r.pairPayload = ""
		r.pairMu.Unlock()
		r.notify() // the window closes its pairing screen now, not when the phone leaves

		frameLimit.Store(maxPayloadSize)
		if err := writeFrame(rw, wAuthed, r.authedMsg(dev.ID, resumeID, now)); err != nil {
			return
		}

	default:
		reason = "auth"
		_ = writeFrame(rw, wError, ErrorMsg{Msg: "auth"})
		return
	}

	authTimer.Stop()

	// The car mode of this phone, if it has one, lives in r.followers and
	// outlives the connection; phoneVoice is how it reaches this one.
	phoneVoice := connVoiceOut{w: rw}
	r.voiceBack(authedDeviceID)
	defer r.voiceLost(authedDeviceID, phoneVoice)
	var rec *recording // the recording being received
	defer func() {
		if rec != nil && rec.job != nil {
			logMessage(rec.job.ref, "cut off after %.1f s", float64(len(rec.data))/(2*liveRate))
			rec.job.orphan() // the phone may come back and ask for it
			return
		}
		rec.drop()
	}()
	recordCh := make(chan recordResult, 1)

	watcher := &connWatcher{
		changeCh: make(chan struct{}, 1),
		exitCh:   make(chan struct{}, 1),
	}

	// The phone's own theme (SetTheme), or "": the desktop's.
	phoneTheme := ""
	palette := func() Palette {
		if p, ok := themePalette(phoneTheme); ok {
			return p
		}
		return r.host.Palette()
	}

	var (
		watchedKey    string
		scrollOffset  int
		lastHashes    []uint64
		lastCols      int
		lastRows      int
		lastPal       Palette = palette()
		lastSessions  []SessionInfo
		fullFrame     bool
		lastFrameTime time.Time
		framePending  bool
		frameTimer    *time.Timer
		frameTimerCh  <-chan time.Time
	)

	// A screen too large for one frame (a huge terminal full of colors)
	// cannot reach the phone: it is told once per watched session, and
	// frames are tried again as the screen changes.
	tooBigSent := false
	sendFrame := func(m FrameMsg) error {
		err := writeFrame(rw, wFrame, m)
		if errors.Is(err, errPayloadTooBig) && !tooBigSent {
			tooBigSent = true
			_ = writeFrame(rw, wError, ErrorMsg{Msg: "frame too large"})
		}
		return err
	}

	triggerFrame := func() {
		if watchedKey == "" {
			return
		}
		framePending = true
		if frameTimer == nil {
			elapsed := time.Since(lastFrameTime)
			wait := 33*time.Millisecond - elapsed
			if wait < 0 {
				wait = 0
			}
			frameTimer = time.NewTimer(wait)
			frameTimerCh = frameTimer.C
		}
	}

	sessionTicker := time.NewTicker(1 * time.Second)
	defer sessionTicker.Stop()

	// The conversation of one pane, followed while the phone asks for it
	// (Reading): chat is nil when nothing is read. A nil ticker gives a nil
	// channel, which never fires in the select below.
	const chatPoll = time.Second
	var (
		chat       agentchat.Source
		chatPane   string
		chatPid    int // the agent's process the reader follows
		chatTicker *time.Ticker
		chatErr    string // the last error sent, so it is not sent twice
		chatUsage  string // the last usage sent
	)
	chatTickCh := func() <-chan time.Time {
		if chatTicker == nil {
			return nil
		}
		return chatTicker.C
	}
	stopChat := func() {
		if chatTicker != nil {
			chatTicker.Stop()
			chatTicker = nil
		}
		chat, chatPane, chatPid, chatErr, chatUsage = nil, "", 0, "", ""
	}
	defer stopChat()

	// The files the chat shows, sent piece by piece as the phone asks.
	media := newMediaServer(rw)
	defer media.close()

	// writeChat writes one Chat, dropping its oldest entries until the
	// payload fits in a frame. Entries is never null on the wire.
	writeChat := func(m ChatMsg) {
		m = fitChat(m)
		if m.Entries == nil {
			m.Entries = []agentchat.Entry{}
		}
		media.show(m.Entries)
		_ = writeFrame(rw, wChat, m)
	}

	// sendChat writes the entries of the pane being read, with the usage its
	// agent told.
	sendChat := func(entries []agentchat.Entry, errText string) {
		m := ChatMsg{Pane: chatPane, Entries: entries, Error: errText}
		m.Usage, m.UsageSetup = r.chatUsage(chat, chatPane)
		chatUsage = usageSig(m.Usage, m.UsageSetup)
		writeChat(m)
	}

	// The jobs to come reach the phone when the list changes: one added,
	// cancelled or run, from the phone, the window or the CLI.
	lastJobs := ""
	sendJobs := func() {
		jobs := r.host.ScheduleList()
		lastJobs = jobsSig(jobs)
		_ = writeFrame(rw, wScheduleJobs, ScheduleJobsMsg{Jobs: jobs})
	}

	// NewTerm runs off the loop (the window may take a while); its result
	// comes back here, or is dropped if the connection is gone.
	type newTermRes struct {
		key string
		err error
	}
	newTermCh := make(chan newTermRes, 1)
	var gate watchGate

	// Images go to the phone after the frame that shows them, prepared
	// off this loop. imgLRU follows the images the phone keeps (see
	// phoneLRU): one it still has is not sent again. Everything starts
	// over when the watched session changes (imgEpoch, sent as View: the
	// phone starts over on a new one).
	type imgResult struct {
		epoch int
		ref   imgRef
		w, h  int // imageRefSize: what the frame's sources refer to
		data  []byte
		err   error
	}
	var (
		imgEpoch    int
		imgLRU      phoneLRU
		imgVisible  = map[imgRef]bool{} // shown by the last frame sent
		imgPending  = map[imgRef]bool{}
		imgFailed   = map[imgRef]bool{} // never retried in this view
		imgInflight int                 // preparations running, all epochs
		imgHeld     []imgResult         // ready while a frame was due
	)
	imgReady := make(chan imgResult)
	const maxImgInflight = 4

	resetImages := func() {
		imgEpoch++
		imgHeld = nil
		imgLRU = nil
		clear(imgVisible)
		clear(imgPending)
		clear(imgFailed)
	}

	startImages := func() {
		t := r.host.Terminal(watchedKey)
		if watchedKey == "" || t == nil {
			return
		}
		for ref := range imgVisible {
			if imgInflight >= maxImgInflight {
				return
			}
			if imgLRU.has(ref) || imgPending[ref] || imgFailed[ref] {
				continue
			}
			imgPending[ref] = true
			imgInflight++
			epoch := imgEpoch
			go func() {
				t.Lock()
				img, ok := t.Image(ref.id)
				t.Unlock()
				res := imgResult{epoch: epoch, ref: ref, err: errImageData}
				if ok && img.Gen == ref.gen {
					res.w, res.h = imageRefSize(img.W, img.H)
					res.data, res.err = phoneImages.get(t, img)
				}
				select {
				case imgReady <- res:
				case <-connDone:
				}
			}()
		}
	}

	// sendImagesAfterFrame is called once a frame showing imgs was sent.
	sendImagesAfterFrame := func(imgs []ImgRect) {
		clear(imgVisible)
		for _, ref := range shownImages(imgs) {
			imgVisible[ref] = true
			imgLRU.touch(ref)
		}
		for ref := range imgFailed {
			if !imgVisible[ref] {
				delete(imgFailed, ref)
			}
		}
		startImages()
	}

	writeImage := func(res imgResult) {
		if res.epoch != imgEpoch || !imgVisible[res.ref] || imgLRU.has(res.ref) {
			return
		}
		err := writeFrame(rw, wImage, ImageMsg{Key: watchedKey, View: imgEpoch, ID: res.ref.id, Gen: res.ref.gen,
			W: res.w, H: res.h, Data: res.data})
		if err == nil {
			imgLRU.add(res.ref)
		} else if errors.Is(err, errPayloadTooBig) {
			imgFailed[res.ref] = true
		}
	}

	// An image ready while a frame is due waits for that frame: the text
	// goes first. An image write already under way still holds the stream
	// until it drains (up to ~1 MB); splitting images, or a stream of
	// their own, would be the next step if 4G shows the lag.
	imageReady := func(res imgResult) {
		imgInflight--
		if res.epoch != imgEpoch {
			startImages()
			return
		}
		if framePending && res.err == nil {
			imgHeld = append(imgHeld, res) // still pending: not prepared again
			startImages()
			return
		}
		delete(imgPending, res.ref)
		if res.err != nil {
			imgFailed[res.ref] = true
		} else {
			writeImage(res)
		}
		startImages()
	}

	// flushImages writes the images held for a frame, once it is out.
	flushImages := func() {
		held := imgHeld
		imgHeld = nil
		for _, res := range held {
			delete(imgPending, res.ref)
			writeImage(res)
		}
		startImages()
	}

	for {
		if !framePending && len(imgHeld) > 0 {
			flushImages()
		}
		select {
		case <-ctx.Done():
			return

		case <-watcher.exitCh:
			if unwatchFunc != nil {
				unwatchFunc()
				unwatchFunc = nil
			}
			watchedKey = ""
			resetImages()
			lastHashes = nil
			framePending = false
			if frameTimer != nil {
				frameTimer.Stop()
				frameTimer = nil
				frameTimerCh = nil
			}
			_ = writeFrame(rw, wExited, struct{}{})

		case <-frameTimerCh:
			frameTimer = nil
			frameTimerCh = nil
			if !framePending || watchedKey == "" {
				framePending = false
				continue
			}
			framePending = false

			select {
			case <-watcher.changeCh:
			default:
			}

			t := r.host.Terminal(watchedKey)
			if t == nil {
				continue
			}

			curPal := palette()
			if curPal != lastPal {
				lastPal = curPal
				_ = writeFrame(rw, wTheme, themeMsg(lastPal))
				fullFrame = true
			}

			cw, ch := watcher.CellPx()
			screen := Capture(t, scrollOffset, lastPal, cw, ch)
			rows := screen.Rows
			cols := screen.Cols
			if fullFrame || len(lastHashes) != rows || lastCols != cols || lastRows != rows {
				lines := make([]FrameLine, rows)
				newHashes := make([]uint64, rows)
				for y := 0; y < rows; y++ {
					lines[y] = FrameLine{Y: y, Runs: screen.Lines[y]}
					newHashes[y] = LineHash(screen.Lines[y])
				}
				err := sendFrame(frameMsg(screen, true, lines))
				if err != nil {
					fullFrame = true
				} else {
					lastHashes = newHashes
					lastCols = cols
					lastRows = rows
					fullFrame = false
					lastFrameTime = time.Now()
					sendImagesAfterFrame(screen.Imgs)
				}
			} else {
				type hashUpdate struct {
					y int
					h uint64
				}
				var diffLines []FrameLine
				var updates []hashUpdate
				for y := 0; y < rows; y++ {
					h := LineHash(screen.Lines[y])
					if h != lastHashes[y] {
						diffLines = append(diffLines, FrameLine{Y: y, Runs: screen.Lines[y]})
						updates = append(updates, hashUpdate{y: y, h: h})
					}
				}
				err := sendFrame(frameMsg(screen, false, diffLines))
				if err != nil {
					fullFrame = true
				} else {
					for _, u := range updates {
						lastHashes[u.y] = u.h
					}
					lastCols = cols
					lastRows = rows
					lastFrameTime = time.Now()
					sendImagesAfterFrame(screen.Imgs)
				}
			}

		case <-watcher.changeCh:
			triggerFrame()

		case res := <-imgReady:
			imageReady(res)

		case rr := <-recordCh:
			if rr.need {
				_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "need", ID: rr.id})
				continue
			}
			if rr.err != nil {
				_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "down", ID: rr.id})
				continue
			}
			text := strings.TrimSpace(rr.text)
			if text == "" {
				_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "empty", ID: rr.id})
				continue
			}
			if agentBlocked(r.host.Sessions(), rr.pane) {
				// An enter typed into the agent's menu could answer it.
				log.Printf("voice: a message refused, the agent of the pane waits on a menu")
				_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "blocked", Text: text, ID: rr.id})
				continue
			}
			// The phone sends what was understood as a Text: the user saw
			// the words while saying them and tapped to end the recording
			// (the cross drops it instead). Nothing is typed from here.
			_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "heard", Text: text, ID: rr.id})

		case nt := <-newTermCh:
			if nt.err != nil {
				_ = writeFrame(rw, wError, ErrorMsg{Msg: "new terminal: failed"})
				continue
			}
			// The list first, so the phone knows the session it watches.
			lastSessions = r.host.Sessions()
			_ = writeFrame(rw, wSessions, SessionsMsg{List: lastSessions})
			_ = writeFrame(rw, wNewTermDone, NewTermDoneMsg{Key: nt.key})

		case <-sessionTicker.C:
			if jobsSig(r.host.ScheduleList()) != lastJobs {
				sendJobs()
			}
			curSessions := r.host.Sessions()
			if !reflect.DeepEqual(curSessions, lastSessions) {
				lastSessions = curSessions
				_ = writeFrame(rw, wSessions, SessionsMsg{List: curSessions})
			}
			curPal := palette()
			if curPal != lastPal {
				lastPal = curPal
				_ = writeFrame(rw, wTheme, themeMsg(lastPal))
				fullFrame = true
				triggerFrame()
			}

		case <-chatTickCh():
			if chat == nil {
				continue
			}
			// The agent left the pane (it quit, or another program took
			// it): there is nothing more to read, and no one asks again.
			name := r.host.Foreground(chatPane)
			if !agentchat.Has(name) {
				pane := chatPane
				stopChat()
				writeChat(ChatMsg{Pane: pane, Error: "the agent left this pane"})
				continue
			}
			// The agent was started again in the same pane: a new process,
			// its own session file. Follow it from the start.
			if pid := r.host.ForegroundPid(chatPane); pid != chatPid {
				chat = r.chatSource(name, pid, chatPane)
				chatPid, chatErr = pid, ""
			}
			list, changed, err := chat.Entries()
			switch {
			case err != nil:
				// A transcript that is not there yet says so every poll:
				// only the first time reaches the phone.
				if err.Error() != chatErr {
					chatErr = err.Error()
					sendChat(nil, err.Error())
				}
			case changed || chatErr != "" || usageSig(r.chatUsage(chat, chatPane)) != chatUsage:
				chatErr = ""
				sendChat(list, "")
			}

		case res, ok := <-frameCh:
			if !ok || res.err != nil {
				return
			}
			r.activity()
			switch res.typ {
			case wList:
				curSessions := r.host.Sessions()
				lastSessions = curSessions
				_ = writeFrame(rw, wSessions, SessionsMsg{List: curSessions})

			case wWatch:
				if d := gate.take(time.Now()); d > 0 {
					hold := time.NewTimer(d)
					select {
					case <-hold.C:
					case <-ctx.Done():
						hold.Stop()
						return
					}
				}
				var wm WatchMsg
				if err := json.Unmarshal(res.payload, &wm); err != nil {
					_ = writeFrame(rw, wError, ErrorMsg{Msg: "invalid watch payload"})
					continue
				}
				if unwatchFunc != nil {
					unwatchFunc()
					unwatchFunc = nil
				}
				select {
				case <-watcher.exitCh:
				default:
				}
				select {
				case <-watcher.changeCh:
				default:
				}
				resetImages()
				unwatch, ok := r.host.Watch(wm.Key, watcher)
				if !ok {
					watchedKey = ""
					lastHashes = nil
					_ = writeFrame(rw, wError, ErrorMsg{Msg: "session not found"})
					continue
				}
				watchedKey = wm.Key
				unwatchFunc = unwatch
				tooBigSent = false
				scrollOffset = 0
				lastHashes = nil
				lastPal = palette()
				_ = writeFrame(rw, wTheme, themeMsg(lastPal))
				fullFrame = true

				t := r.host.Terminal(watchedKey)
				if t != nil {
					// Selecting a terminal takes it, as an input does: at
					// the phone's size once it sent one (the Size after
					// Watch applies then), the session's size until then.
					// A peek leaves it as it is.
					if !wm.Peek {
						if c, _ := watcher.Size(); c == 0 {
							t.Lock()
							watcher.setSize(t.Size())
							t.Unlock()
						}
						r.host.Take(watchedKey, watcher)
					}
					cw, ch := watcher.CellPx()
					screen := Capture(t, 0, lastPal, cw, ch)
					rows := screen.Rows
					lines := make([]FrameLine, rows)
					lastHashes = make([]uint64, rows)
					for y := 0; y < rows; y++ {
						lines[y] = FrameLine{Y: y, Runs: screen.Lines[y]}
						lastHashes[y] = LineHash(screen.Lines[y])
					}
					fullFrame = false
					err := sendFrame(frameMsg(screen, true, lines))
					if err == nil {
						lastCols = screen.Cols
						lastRows = screen.Rows
						lastFrameTime = time.Now()
						sendImagesAfterFrame(screen.Imgs)
					}
				}

			case wUnwatch:
				if unwatchFunc != nil {
					unwatchFunc()
					unwatchFunc = nil
				}
				watchedKey = ""
				resetImages()
				lastHashes = nil
				framePending = false
				if frameTimer != nil {
					frameTimer.Stop()
					frameTimer = nil
					frameTimerCh = nil
				}

			case wSize:
				var sm SizeMsg
				if err := json.Unmarshal(res.payload, &sm); err != nil {
					continue
				}
				if sm.Cols <= 0 || sm.Rows <= 0 {
					_ = writeFrame(rw, wError, ErrorMsg{Msg: "invalid size"})
					continue
				}
				cols := sm.Cols
				if cols < 2 {
					cols = 2
				} else if cols > 500 {
					cols = 500
				}
				rows := sm.Rows
				if rows < 1 {
					rows = 1
				} else if rows > 300 {
					rows = 300
				}
				watcher.setSize(cols, rows)
				watcher.setCellPx(sm.CW, sm.CH)
				if watchedKey != "" {
					r.host.SetSize(watchedKey, watcher)
					fullFrame = true
					triggerFrame()
				}

			case wScroll:
				var sc ScrollMsg
				if err := json.Unmarshal(res.payload, &sc); err != nil {
					continue
				}
				offset := sc.Offset
				if offset < 0 {
					offset = 0
				}
				if watchedKey != "" {
					t := r.host.Terminal(watchedKey)
					if t != nil {
						t.Lock()
						hist := t.HistoryLen()
						t.Unlock()
						if offset > hist {
							offset = hist
						}
					}
				}
				scrollOffset = offset
				fullFrame = true
				triggerFrame()

			case wNewTerm:
				if err := r.newTerms.start(authedDeviceID, time.Now()); err != nil {
					_ = writeFrame(rw, wError, ErrorMsg{Msg: err.Error()})
					continue
				}
				cols, rows := watcher.Size()
				if cols <= 0 || rows <= 0 {
					cols, rows = 80, 24
				}
				dev := authedDeviceID
				go func() {
					key, err := r.host.NewTerm(cols, rows)
					// Ended before the phone hears of it: its next NewTerm
					// is never refused as busy.
					r.newTerms.end(dev)
					select {
					case newTermCh <- newTermRes{key: key, err: err}:
					case <-connDone:
					}
				}()

			case wSetTheme:
				var tm SetThemeMsg
				if err := json.Unmarshal(res.payload, &tm); err != nil {
					continue
				}
				if _, ok := themePalette(tm.Name); !ok && tm.Name != "" {
					_ = writeFrame(rw, wError, ErrorMsg{Msg: "unknown theme"})
					continue
				}
				phoneTheme = tm.Name
				if curPal := palette(); curPal != lastPal {
					lastPal = curPal
					if watchedKey != "" {
						_ = writeFrame(rw, wTheme, themeMsg(lastPal))
						fullFrame = true
						triggerFrame()
					}
				}

			case wPushSub:
				var pm PushSubMsg
				if err := json.Unmarshal(res.payload, &pm); err != nil {
					continue
				}
				if err := r.setPush(authedDeviceID, pm); err != nil {
					_ = writeFrame(rw, wError, ErrorMsg{Msg: err.Error()})
				}

			case wWheel:
				var wm WheelMsg
				if err := json.Unmarshal(res.payload, &wm); err != nil || wm.Steps == 0 || watchedKey == "" {
					continue
				}
				t := r.host.Terminal(watchedKey)
				if t == nil {
					continue
				}
				steps := min(max(wm.Steps, -maxWheelSteps), maxWheelSteps)
				t.Lock()
				cols, rows := t.Size()
				hist := t.HistoryLen()
				t.Unlock()
				x := min(max(wm.X, 0), cols-1)
				y := min(max(wm.Y, 0), rows-1)
				b, app := keys.Wheel(t.Modes(), steps, x, y)
				if !app {
					// No full-screen program: the history, 3 lines a
					// notch as in the window.
					scrollOffset = min(max(scrollOffset+steps*3, 0), hist)
					fullFrame = true
					triggerFrame()
					continue
				}
				if scrollOffset != 0 {
					scrollOffset = 0
					fullFrame = true
					triggerFrame()
				}
				if len(b) > 0 {
					r.host.Input(watchedKey, watcher, b)
				}

			case wBottom:
				var bm BottomMsg
				if err := json.Unmarshal(res.payload, &bm); err != nil || watchedKey == "" {
					continue
				}
				t := r.host.Terminal(watchedKey)
				if t == nil {
					continue
				}
				if scrollOffset != 0 {
					scrollOffset = 0
					fullFrame = true
					triggerFrame()
				}
				modes := t.Modes()
				if _, app := keys.Wheel(modes, 1, 0, 0); !app {
					continue
				}
				var b []byte
				if r.host.Foreground(watchedKey) == "claude" {
					// Claude Code keeps adding lines below: only its own
					// key lands on the last one.
					b, _ = keys.EncodeTokens([]string{"ctrl+end"}, modes)
				} else if bm.Steps > 0 {
					t.Lock()
					cols, rows := t.Size()
					t.Unlock()
					n := min(bm.Steps+bottomMargin, maxBottomSteps)
					b, _ = keys.Wheel(modes, -n, cols/2, rows/2)
				}
				if len(b) > 0 {
					r.host.Input(watchedKey, watcher, b)
				}

			case wText:
				var tm TextMsg
				if err := json.Unmarshal(res.payload, &tm); err != nil {
					continue
				}
				if watchedKey != "" {
					t := r.host.Terminal(watchedKey)
					if t != nil && tm.ID != "" {
						if r.typed.has(authedDeviceID, tm.ID) {
							_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "typed", Ref: tm.ID})
							continue
						}
						// It may come long after it was said: the agent can
						// be in a menu by now, which an enter would answer.
						if agentBlocked(r.host.Sessions(), watchedKey) {
							logMessage(tm.ID, "not typed, the agent waits on a menu")
							_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "blocked", Ref: tm.ID})
							continue
						}
						// Two connections of the phone may overlap: only one types it.
						if !r.typed.first(authedDeviceID, tm.ID, time.Now()) {
							_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "typed", Ref: tm.ID})
							continue
						}
					}
					if t != nil {
						// Codex can mistake Enter for part of a burst of
						// keystrokes. End the paste explicitly even on one line.
						modes := t.Modes()
						pasteLine := tm.Enter && modes&vt.ModeBracketedPaste != 0 && r.host.Foreground(watchedKey) == "codex"
						b := encodeText(tm.Text, modes, pasteLine)
						if scrollOffset != 0 {
							scrollOffset = 0
							fullFrame = true
							triggerFrame()
						}
						if len(b) > 0 {
							r.host.Input(watchedKey, watcher, b)
						}
						if tm.Enter {
							if len(b) > 0 {
								// Here and not in a timer: what the phone
								// sends next must come after this return.
								time.Sleep(enterGap)
							}
							r.host.Input(watchedKey, watcher, []byte("\r"))
						}
						if tm.ID != "" {
							logMessage(tm.ID, "typed")
							_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "typed", Ref: tm.ID})
						}
					}
				}

			case wKeys:
				var km KeysMsg
				if err := json.Unmarshal(res.payload, &km); err != nil {
					continue
				}
				if len(km.Names) == 0 {
					continue
				}
				if watchedKey != "" {
					valid := true
					for _, name := range km.Names {
						if !isValidKeyName(name) {
							valid = false
							break
						}
					}
					if !valid {
						_ = writeFrame(rw, wError, ErrorMsg{Msg: "unknown key"})
						continue
					}
					t := r.host.Terminal(watchedKey)
					if t != nil {
						encoded, err := keys.EncodeTokens(km.Names, t.Modes())
						if err != nil {
							_ = writeFrame(rw, wError, ErrorMsg{Msg: err.Error()})
							continue
						}
						if scrollOffset != 0 {
							scrollOffset = 0
							fullFrame = true
							triggerFrame()
						}
						r.host.Input(watchedKey, watcher, encoded)
					}
				}

			case wSchedule:
				var sm ScheduleMsg
				if err := json.Unmarshal(res.payload, &sm); err != nil {
					_ = writeFrame(rw, wScheduleDone, ScheduleDoneMsg{Error: "invalid schedule"})
					continue
				}
				key := cmp.Or(sm.Pane, watchedKey)
				if key == "" {
					_ = writeFrame(rw, wScheduleDone, ScheduleDoneMsg{Error: "no terminal selected"})
					continue
				}
				job, err := r.host.Schedule(key, sm.At, sm.Text)
				if err != nil {
					_ = writeFrame(rw, wScheduleDone, ScheduleDoneMsg{Pane: key, Error: err.Error()})
					continue
				}
				_ = writeFrame(rw, wScheduleDone, ScheduleDoneMsg{ID: job.ID, Pane: key, RunAt: job.RunAt, Desc: job.Desc})
				sendJobs()

			case wScheduleList:
				sendJobs()

			case wScheduleCancel:
				var cm ScheduleCancelMsg
				if err := json.Unmarshal(res.payload, &cm); err != nil || cm.ID == "" {
					_ = writeFrame(rw, wScheduleDone, ScheduleDoneMsg{Error: "invalid cancel"})
					continue
				}
				if !r.host.ScheduleCancel(cm.ID) {
					_ = writeFrame(rw, wScheduleDone, ScheduleDoneMsg{ID: cm.ID, Cancelled: true, Error: "already run or cancelled"})
				} else {
					_ = writeFrame(rw, wScheduleDone, ScheduleDoneMsg{ID: cm.ID, Cancelled: true})
				}
				sendJobs()

			case wLimitQuery:
				var lq LimitQueryMsg
				_ = json.Unmarshal(res.payload, &lq)
				key := cmp.Or(lq.Pane, watchedKey)
				lm, err := r.host.DetectLimit(key)
				if err != nil {
					lm = LimitMsg{}
				}
				lm.Pane = key
				_ = writeFrame(rw, wLimit, lm)

			case wVoice:
				var vm VoiceMsg
				if err := json.Unmarshal(res.payload, &vm); err != nil {
					continue
				}
				switch {
				case vm.Skip:
					if f := r.follower(authedDeviceID); f != nil {
						f.Skip()
					}
				case vm.Stop:
					if f := r.follower(authedDeviceID); f != nil {
						f.Hush()
					}
				case vm.On:
					r.voiceOn(authedDeviceID, vm.Pane, phoneVoice)
				default:
					r.voiceOff(authedDeviceID, vm.Pane)
				}

			case wVoicePick:
				var pm VoicePickMsg
				if err := json.Unmarshal(res.payload, &pm); err != nil {
					continue
				}
				if have := r.voicePick(); have != nil {
					sw := r.voiceSvc.(voice.Switcher)
					choose, label := sw.Choose, pm.Label
					switch {
					case pm.STT != "":
						choose, label = sw.ChooseTranscription, pm.STT
					case label == "" && len(have.Labels) > 1: // an older app: one voice or the other
						label = have.Labels[0]
						if pm.Light {
							label = have.Labels[1]
						}
					}
					if err := choose(label); err != nil {
						log.Printf("voice: %v", err)
					}
					_ = writeFrame(rw, wVoicePick, r.voicePick())
				}

			case wRecord:
				var rm RecordMsg
				if err := json.Unmarshal(res.payload, &rm); err != nil {
					continue
				}
				f := r.follower(authedDeviceID)
				if rm.Ask && f != nil {
					job, id, pane := r.jobs.get(authedDeviceID, rm.Ref), rm.ID, f.Pane()
					logMessage(rm.Ref, "asked for by the phone, known %v", job != nil)
					if job == nil {
						_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "need", ID: id})
						continue
					}
					// The connection it came on may not know yet that it is dead.
					job.orphan()
					go func() {
						select {
						case <-job.done:
						case <-connDone:
							return
						}
						select {
						case recordCh <- recordResult{id: id, pane: pane, text: job.text, need: job.err != nil}:
						case <-connDone:
						}
					}()
					continue
				}
				if rm.Cancel || f == nil {
					rec.drop()
					rec = nil
					continue
				}
				if rec == nil || rec.id != rm.ID {
					if rm.Seq != 0 {
						continue // the end of a recording dropped or cancelled
					}
					rec.drop() // a new recording replaces one never finished
					rec = &recording{id: rm.ID, isLive: rm.Live}
					if rm.Ref != "" {
						rec.job = r.jobs.start(authedDeviceID, rm.Ref, time.Now())
						logMessage(rm.Ref, "begins, kept by the phone %v", rm.Again)
					}
					if !rm.Again {
						f.Hush() // the phone stopped playing to listen: the rest is not wanted
					}
					if rm.Live && !rm.Again && r.voiceSvc != nil {
						id, job := rm.ID, rec.job
						// The words understood so far go to the phone as
						// they come; partial never runs after Abort or
						// Finish returns.
						rec.live = r.voiceSvc.TranscribeLive(context.Background(), liveRate, func(text string, silence time.Duration) {
							if job != nil {
								job.partial(text, silence)
							}
							_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "partial", Text: text, ID: id, Silence: int(silence.Milliseconds())})
						})
						if job != nil {
							job.mu.Lock()
							job.live = rec.live
							job.mu.Unlock()
						}
					}
				}
				limit := maxRecord
				if rec.isLive {
					limit = maxLiveRecord
				}
				if rm.Seq != rec.next || rec.refused {
					rec.refused = true
					rec.drop()
				} else {
					rec.next++
					if len(rec.data)+len(rm.Data) > limit {
						rec.refused, rec.data = true, nil
						rec.drop()
					} else {
						rec.data = append(rec.data, rm.Data...)
						if rec.live != nil && len(rm.Data) > 0 {
							rec.live.Write(rm.Data)
						}
					}
				}
				if !rm.Last {
					continue
				}
				done := rec
				rec = nil
				if done.refused {
					_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "empty", ID: done.id})
					continue
				}
				svc, pane := r.voiceSvc, f.Pane()
				if svc == nil {
					_ = writeFrame(rw, wVoiceStatus, VoiceStatusMsg{Kind: "down", ID: done.id})
					continue
				}
				job := done.job
				if job == nil {
					job = &voiceJob{done: make(chan struct{})}
				}
				logMessage(job.ref, "all here, %.1f s", float64(len(done.data))/(2*liveRate))
				job.finish(func(ctx context.Context) (string, error) {
					if done.job == nil {
						// A phone gone takes with it a transcription it
						// could not ask for later.
						c, cancel := context.WithCancel(ctx)
						defer cancel()
						go func() {
							select {
							case <-connDone:
								cancel()
							case <-c.Done():
							}
						}()
						ctx = c
					}
					switch {
					case done.live != nil:
						text, err := done.live.Finish(ctx)
						if err != nil && ctx.Err() == nil {
							// The live route failed (an older gladyss, one
							// busy, a cut): the whole recording goes the
							// usual way.
							text, err = svc.Transcribe(ctx, voice.PCMWAV(done.data, liveRate))
						}
						return text, err
					case done.isLive:
						return svc.Transcribe(ctx, voice.PCMWAV(done.data, liveRate))
					default:
						return svc.Transcribe(ctx, done.data)
					}
				})
				go func() {
					select {
					case <-job.done:
					case <-connDone:
						return
					}
					select {
					case recordCh <- recordResult{id: done.id, pane: pane, text: job.text, err: job.err}:
					case <-connDone:
					}
				}()

			case wMedia:
				var mm MediaMsg
				if err := json.Unmarshal(res.payload, &mm); err == nil {
					media.ask(mm)
				}

			case wReading:
				var rm ReadingMsg
				if err := json.Unmarshal(res.payload, &rm); err != nil {
					continue
				}
				if !rm.On {
					stopChat()
					continue
				}
				pane := rm.Pane
				name := r.host.Foreground(pane)
				if !agentchat.Has(name) {
					// Nothing to follow: say so once, and stay off.
					writeChat(ChatMsg{Pane: pane, Error: "no readable chat in this pane"})
					continue
				}
				stopChat() // another pane replaces what was read
				chatPid = r.host.ForegroundPid(pane)
				chat = r.chatSource(name, chatPid, pane)
				chatPane = pane
				chatTicker = time.NewTicker(chatPoll)
				list, _, err := chat.Entries()
				if err != nil {
					chatErr = err.Error()
					sendChat(nil, err.Error())
				} else {
					sendChat(list, "")
				}
			}
		}
	}
}

// fitChat drops the oldest entries of m until its JSON fits in one frame,
// keeping the newest: the phone shows the end of the conversation. An error
// message is cut instead, it is one line of text.
func fitChat(m ChatMsg) ChatMsg {
	limit := maxPayloadSize - 1024
	for len(chatJSON(m)) > limit && len(m.Entries) > 0 {
		m.Entries = m.Entries[1:]
	}
	if len(chatJSON(m)) > limit {
		m.Error = agentchat.Clip(m.Error)
		if len(chatJSON(m)) > limit {
			m.Error = ""
		}
	}
	return m
}

// chatUsage is the usage told by the agent that chat follows in pane, nil for
// none; setup says that Claude Code was not set up to tell it.
func (r *Remote) chatUsage(chat agentchat.Source, pane string) (u *agentchat.Usage, setup bool) {
	u = agentchat.UsageOf(chat, time.Now())
	setup = u == nil && r.host.Foreground(pane) == "claude" &&
		!voicehook.StatusInstalled(filepath.Join(r.chatDirs.Claude, "settings.json"))
	return u, setup
}

// usageSig tells two usages apart.
func usageSig(u *agentchat.Usage, setup bool) string {
	b, _ := json.Marshal(u)
	return fmt.Sprint(string(b), setup)
}

// chatJSON is m as it goes on the wire; an entry list left empty stays null,
// which writeChat turns into [] before writing.
func chatJSON(m ChatMsg) []byte {
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return b
}

// An authenticated phone selects a session with one Watch per tap; one
// that sends them in a loop is slowed to watchRate per second after a
// burst of watchBurst. Held rather than dropped: the messages after a
// Watch (keys, text) must reach the session it selected.
const (
	watchRate  = 4
	watchBurst = 4
)

// watchGate is a token bucket for one connection's Watch messages.
type watchGate struct {
	tokens float64
	last   time.Time
}

// take spends a token at now and returns how long the Watch must wait.
func (g *watchGate) take(now time.Time) time.Duration {
	if g.last.IsZero() {
		g.tokens, g.last = watchBurst, now
	}
	if now.After(g.last) {
		g.tokens = min(watchBurst, g.tokens+now.Sub(g.last).Seconds()*watchRate)
		g.last = now
	}
	g.tokens--
	if g.tokens >= 0 {
		return 0
	}
	return time.Duration(-g.tokens / watchRate * float64(time.Second))
}

// jobsSig tells two lists of jobs apart; the seconds left do not count.
func jobsSig(jobs []ScheduleJob) string {
	var b strings.Builder
	for _, j := range jobs {
		b.WriteString(j.ID)
		b.WriteString(j.RunAt)
		b.WriteByte(';')
	}
	return b.String()
}
