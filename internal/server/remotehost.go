package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ThiraSoft/neonmux/internal/agentchat"
	"github.com/ThiraSoft/neonmux/internal/remote"
	"github.com/ThiraSoft/neonmux/internal/theme"
	"github.com/ThiraSoft/neonmux/vt"
)

// Options configures the daemon.
type Options struct {
	Remote     remote.Config
	RemoteOn   bool     // config "remote": true, enable at a normal start
	Scrollback int      // of the terminals the daemon opens itself; 0: the default
	Relaunch   []string // restore_commands, for the terminals restored without a window
}

// remoteHost gives the remote control server access to the sessions. The
// phone follows the same ownership rule as a window watcher (watch.go).
type remoteHost struct {
	s      *Server
	layout layoutCache
}

var _ remote.Host = (*remoteHost)(nil)

// layoutPane is the part of the window's layout.json the phone needs.
type layoutPane struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Garage bool   `json:"garage"`
	Path   string `json:"path"` // of a terminal: its directory
}

// maxLayout caps the layout file read for the phone's list.
const maxLayout = 4 << 20

// readLayout reads the pane names and garage marks the window saved. A
// missing, oversized or broken file only means no marks.
func readLayout(path string) map[string]layoutPane {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxLayout+1))
	if err != nil || len(data) > maxLayout {
		return nil
	}
	var st struct {
		Panes []layoutPane `json:"panes"`
	}
	if json.Unmarshal(data, &st) != nil {
		return nil
	}
	out := make(map[string]layoutPane, len(st.Panes))
	for _, p := range st.Panes {
		if p.Key != "" {
			out[p.Key] = p
		}
	}
	return out
}

// layoutCache keeps the last layout read, so a phone asking for the list
// over and over does not parse the file each time: it is read again when
// its modification time or size changes.
type layoutCache struct {
	mu    sync.Mutex
	mtime time.Time
	size  int64
	panes map[string]layoutPane
	reads int // files parsed, for tests
}

func (c *layoutCache) get(path string) map[string]layoutPane {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, err := os.Stat(path)
	if err != nil {
		c.mtime, c.size, c.panes = time.Time{}, 0, nil
		return nil
	}
	if c.reads > 0 && st.ModTime().Equal(c.mtime) && st.Size() == c.size {
		return c.panes
	}
	c.reads++
	c.mtime, c.size = st.ModTime(), st.Size()
	c.panes = readLayout(path)
	return c.panes
}

var progStateNames = map[vt.ProgState]string{
	vt.PSIdle: "idle", vt.PSWorking: "working", vt.PSDone: "done", vt.PSError: "error", vt.PSBlocked: "blocked",
}

// Sessions lists the sessions like the window's picker: blocked agents
// first, then the other agents from most to least urgent, then the rest by
// key. Spares are left out.
func (h *remoteHost) Sessions() []remote.SessionInfo {
	layout := h.layout.get(filepath.Join(h.s.dir, "layout.json"))
	type entry struct {
		info  remote.SessionInfo
		state vt.ProgState
		since int64
	}
	var list []entry
	for _, se := range h.s.list() {
		if se.ephemeral.Load() {
			continue
		}
		e := entry{info: remote.SessionInfo{Key: se.key, Cwd: se.s.Cwd()}}
		lp := layout[se.key]
		e.info.Name, e.info.Garage = lp.Name, lp.Garage
		fg := se.s.ForegroundName()
		if e.info.Name == "" {
			e.info.Name = fg
		}
		if agentchat.Has(fg) {
			e.info.Chat = fg
		}
		if ps, ok := se.s.Term.ProgramStatus(); ok {
			e.state, e.since = ps.State, ps.Since.UnixNano()
			e.info.Agent = &remote.AgentInfo{State: progStateNames[ps.State], Kind: ps.Kind, Msg: ps.Msg, Since: ps.Since}
		}
		list = append(list, e)
	}
	slices.SortFunc(list, func(x, y entry) int {
		// A higher ProgState is more urgent; no status (0) comes last.
		if x.state != y.state {
			return int(y.state) - int(x.state)
		}
		if x.state != 0 && x.since != y.since {
			if x.since < y.since {
				return -1
			}
			return 1
		}
		return strings.Compare(x.info.Key, y.info.Key)
	})
	out := make([]remote.SessionInfo, len(list))
	for i, e := range list {
		out[i] = e.info
	}
	return out
}

func (h *remoteHost) Watch(key string, w remote.Watcher) (func(), bool) {
	se := h.s.get(key)
	if se == nil || se.ephemeral.Load() {
		return nil, false
	}
	return se.addWatcher(w)
}

func (h *remoteHost) Terminal(key string) *vt.Terminal {
	if se := h.s.get(key); se != nil && !se.ephemeral.Load() {
		return se.s.Terminal()
	}
	return nil
}

func (h *remoteHost) Foreground(key string) string {
	if se := h.s.get(key); se != nil && !se.ephemeral.Load() {
		return se.s.ForegroundName()
	}
	return ""
}

func (h *remoteHost) ForegroundPid(key string) int {
	if se := h.s.get(key); se != nil && !se.ephemeral.Load() {
		return se.s.ForegroundPgid()
	}
	return 0
}

// Input goes through the ownership rule: w takes the session and its size.
func (h *remoteHost) Input(key string, w remote.Watcher, b []byte) {
	se := h.s.get(key)
	if se == nil || se.ephemeral.Load() {
		return
	}
	h.s.inputFrom(se, w, b)
}

// Take is the ownership rule of Input without the input: the phone that
// selects a session takes it and its size.
func (h *remoteHost) Take(key string, w remote.Watcher) {
	se := h.s.get(key)
	if se == nil || w == nil || se.ephemeral.Load() {
		return
	}
	h.s.takeSize(se, w)
}

// SetSize applies w's size only if w owns the session, within the bounds
// the wire protocol accepts.
func (h *remoteHost) SetSize(key string, w remote.Watcher) {
	se := h.s.get(key)
	if se == nil || w == nil || se.getOwner() != any(w) {
		return
	}
	cols, rows := w.Size()
	cols, rows = min(max(cols, 2), 500), min(max(rows, 1), 300)
	pxW, pxH := phonePixels(w, se.s.Term, cols, rows)
	tc, tr := sizeOf(se.s.Term)
	curW, curH := se.s.Term.PixelSize()
	if tc == cols && tr == rows && curW == pxW && curH == pxH {
		return
	}
	h.s.resize(se, ResizeReq{Cols: cols, Rows: rows, PxW: pxW, PxH: pxH})
	h.s.markPhoneSized(se)
}

// desktopIdle is how long after the last key in a window nobody is taken to
// be at the machine anymore.
const desktopIdle = 2 * time.Minute

// DesktopActive reports someone typing in a window lately: an agent that
// starts waiting then needs no notification on the phone.
func (h *remoteHost) DesktopActive() bool {
	last := h.s.windowInput.Load()
	return last != 0 && time.Since(time.Unix(0, last)) < desktopIdle
}

// Palette is the window's theme when it sent one, else the default theme.
func (h *remoteHost) Palette() remote.Palette {
	h.s.mu.Lock()
	c := h.s.colors
	h.s.mu.Unlock()
	var p remote.Palette
	if c != nil {
		p.FG, p.BG, p.Cursor, p.P = c.FG, c.BG, c.Cursor, c.Palette
		p.Accent, p.Accent2 = c.Accent, c.Accent2
		// Colors saved or sent by a version without accents.
		if p.Accent == ([3]uint8{}) && p.Accent2 == ([3]uint8{}) {
			p.Accent, p.Accent2 = c.Cursor, c.Palette[6]
		}
		return p
	}
	th := theme.Get(theme.Default)
	p.FG, p.BG, p.Cursor = theme.RGB(th.FG), theme.RGB(th.BG), theme.RGB(th.Cursor)
	p.Accent, p.Accent2 = theme.RGB(th.Accent), theme.RGB(th.Accent2)
	for i := range p.P {
		p.P[i] = theme.RGB(th.Palette(uint8(i)))
	}
	return p
}

// newTermWait is how long the window has to open a terminal the phone
// asked for before the daemon opens it itself.
const newTermWait = 5 * time.Second

// validKey reports a session key as the window makes them (ui newKey): 16
// hex digits.
func validKey(k string) bool {
	if len(k) != 16 {
		return false
	}
	_, err := hex.DecodeString(k)
	return err == nil
}

// errRestarting refuses a phone's new terminal during a hot restart.
var errRestarting = errors.New("neonmux is restarting")

// NewTerm opens a terminal for the phone. With a window, the window opens
// it as it opens its own (its layout stays the source of truth), under a
// key the daemon picks so it knows which session to wait for. Without one,
// or if the window does not open it in time, the daemon opens it with the
// window's defaults (shell, home directory) at the phone's size, and the
// next window adopts it.
func (h *remoteHost) NewTerm(cols, rows int) (string, error) {
	s := h.s
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	key := hex.EncodeToString(b[:])
	s.mu.Lock()
	gui := s.gui
	s.mu.Unlock()
	if gui != nil && gui.proto.Load() >= 3 {
		gui.sendJSON(MsgRequest, "", Request{Cmd: "remote-new", Args: []string{key}})
		deadline := time.Now().Add(s.newTermWait)
		for time.Now().Before(deadline) {
			if se := s.get(key); se != nil && !se.ephemeral.Load() {
				return key, nil
			}
			if s.upgrading.Load() {
				return "", errRestarting
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	// A hot restart hands over the sessions it lists when it starts: one
	// opened during it could be left out, a shell nobody can reach.
	if s.upgrading.Load() {
		return "", errRestarting
	}
	home, _ := os.UserHomeDir()
	if _, err := s.spawn(CreateReq{Key: key, Argv: s.newTermArgv, Dir: home, Env: s.paneEnv(key),
		Cols: min(max(cols, 2), 500), Rows: min(max(rows, 1), 300), Scrollback: s.scrollback}); err != nil {
		return "", err
	}
	s.mu.Lock()
	// A window may have opened it meanwhile (late): then it is not an orphan.
	if se := s.sessions[key]; se != nil && se.att.Load() == nil {
		s.orphans[key] = true
	}
	s.mu.Unlock()
	return key, nil
}

// paneEnv is the environment of a terminal the daemon opens itself, as the
// window's paneEnv: NEONMUX_BIN is the running binary.
func (s *Server) paneEnv(key string) []string {
	env := []string{"NEONMUX_PANE=" + key, "NEONMUX_SOCK=" + s.sock}
	if exe, err := os.Executable(); err == nil {
		env = append(env, "PATH="+os.Getenv("PATH")+":"+filepath.Dir(exe), "NEONMUX_BIN="+exe)
	}
	return env
}

func (h *remoteHost) Schedule(key, atStr, text string) (remote.ScheduleJob, error) {
	return h.s.Schedule(key, atStr, text)
}

func (h *remoteHost) DetectLimit(key string) (remote.LimitMsg, error) {
	return h.s.DetectLimit(key)
}

func (h *remoteHost) ScheduleList() []remote.ScheduleJob { return h.s.ScheduleList() }

func (h *remoteHost) ScheduleCancel(id string) bool { return h.s.ScheduleCancel(id) }

// restoreLayout brings back from disk the terminals of the window's layout,
// as the window does when it opens, so a phone finds them without a window.
// A window opening later attaches to them, at its own size. A terminal that
// has no valid snapshot is left for the window.
func (s *Server) restoreLayout() {
	for key, lp := range readLayout(filepath.Join(s.dir, "layout.json")) {
		if !validKey(key) || s.get(key) != nil {
			continue
		}
		data, err := os.ReadFile(s.snapPath(key))
		if err != nil {
			continue
		}
		// The size of the snapshot, for the PTY to match the screen it shows.
		saved := vt.New(2, 1, 0)
		if saved.LoadSnapshot(data) != nil {
			continue
		}
		cols, rows := sizeOf(saved)
		if _, err := s.spawn(CreateReq{Key: key, Argv: s.newTermArgv, Dir: lp.Path, Env: s.paneEnv(key),
			Cols: cols, Rows: rows, Scrollback: s.scrollback, Restore: true, Relaunch: s.relaunch}); err != nil {
			log.Printf("remote control: restoring %s: %v", key, err)
		}
	}
}

// sendAdopt asks a window that just said hello to put the terminals the
// daemon opened for the phone in its layout (garage).
func (s *Server) sendAdopt(c *conn) {
	s.mu.Lock()
	var keys []string
	for key := range s.orphans {
		if s.sessions[key] == nil {
			delete(s.orphans, key) // ended before any window saw it
			continue
		}
		keys = append(keys, key)
	}
	s.mu.Unlock()
	if len(keys) > 0 {
		slices.Sort(keys)
		c.sendJSON(MsgRequest, "", Request{Cmd: "remote-adopt", Args: keys})
	}
}

// remoteJob is a command from a window, run by remoteWorker.
type remoteJob struct {
	c   *conn
	cmd RemoteCmd
}

// remoteSend asks pushRemoteState for the state to one window, with an
// error message or not.
type remoteSend struct {
	c   *conn
	err string
}

// initRemote loads the remote server (nothing listens yet). The window
// commands run one at a time, in order, off the window's read loop.
func (s *Server) initRemote(opt Options) error {
	cfg := opt.Remote
	if cfg.Dir == "" {
		cfg.Dir = filepath.Join(s.dir, "remote")
	}
	r, err := remote.New(cfg, &remoteHost{s: s})
	if err != nil {
		s.remErr = err.Error()
		return err
	}
	s.rem, s.remCfg = r, cfg
	s.remKick = make(chan struct{}, 1)
	s.remSends = make(chan remoteSend, 64)
	s.remJobs = make(chan remoteJob, 16)
	r.OnChange(func() {
		select {
		case s.remKick <- struct{}{}:
		default:
		}
	})
	go s.pushRemoteState()
	go s.remoteWorker()
	return nil
}

// startRemote enables the server at daemon start: after a hot restart if
// it was on (remote/active left by upgrade), otherwise if the config asks.
// A remote/active left by a crash does not turn it on.
func (s *Server) startRemote(resumed, on bool) {
	if s.rem == nil {
		return
	}
	active := filepath.Join(s.remCfg.Dir, "active")
	if resumed {
		_, err := os.Stat(active)
		on = err == nil
	} else {
		_ = os.Remove(active)
	}
	if !on {
		return
	}
	if err := s.rem.Enable(); err != nil {
		log.Printf("remote control: %v", err)
		return
	}
	// A hot restart keeps its terminals running; a real start has none yet.
	if !resumed {
		s.restoreLayout()
	}
}

// remoteState is the state sent to windows.
func (s *Server) remoteState() remote.State {
	if s.rem == nil {
		return remote.State{Err: "remote control unavailable: " + s.remErr}
	}
	return s.rem.State()
}

// pushRemoteState is the only sender of the remote state to windows, so
// they cannot be passed by an older one: every state is read when it is
// sent, and every change kicks a new send to all proto 3 windows after it.
func (s *Server) pushRemoteState() {
	for {
		select {
		case <-s.remKick:
			st := s.rem.State()
			for _, c := range s.remoteWindows() {
				c.sendJSON(MsgRemoteState, "", st)
			}
		case r := <-s.remSends:
			st := s.rem.State()
			if r.err != "" {
				st.Err = r.err
			}
			r.c.sendJSON(MsgRemoteState, "", st)
		}
	}
}

// sendRemoteState sends the state to c (after its hello, or with the error
// of its command) through pushRemoteState.
func (s *Server) sendRemoteState(c *conn, errMsg string) {
	if s.rem == nil {
		st := s.remoteState() // never changes: no ordering to keep
		if errMsg != "" {
			st.Err = errMsg
		}
		c.sendJSON(MsgRemoteState, "", st)
		return
	}
	select {
	case s.remSends <- remoteSend{c: c, err: errMsg}:
	default:
		// Full: a state to every window still reaches c (it is registered
		// before its first frame is read). Only the error text is lost.
		select {
		case s.remKick <- struct{}{}:
		default:
		}
	}
}

func (s *Server) remoteWindows() []*conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*conn
	for c := range s.wins {
		if c.proto.Load() >= 3 {
			out = append(out, c)
		}
	}
	return out
}

// remoteFromWindow queues a MsgRemote. Only a window that said proto 3 or
// more may drive the server; anything else is ignored.
func (s *Server) remoteFromWindow(c *conn, data []byte) {
	if c.proto.Load() < 3 {
		return
	}
	var cmd RemoteCmd
	if json.Unmarshal(data, &cmd) != nil {
		cmd = RemoteCmd{Op: "invalid"}
	}
	if s.rem == nil {
		s.sendRemoteState(c, "")
		return
	}
	select {
	case s.remJobs <- remoteJob{c: c, cmd: cmd}:
	default:
		s.sendRemoteState(c, "remote control busy")
	}
}

func (s *Server) remoteWorker() {
	for j := range s.remJobs {
		if err := s.remoteOp(j.cmd); err != nil {
			s.sendRemoteState(j.c, err.Error())
		}
	}
}

// remoteOp runs one command. remMu keeps it apart from the hot restart,
// which closes the server before exec.
func (s *Server) remoteOp(cmd RemoteCmd) error {
	s.remMu.Lock()
	defer s.remMu.Unlock()
	if s.upgrading.Load() {
		return errors.New("the daemon is restarting")
	}
	switch cmd.Op {
	case "on":
		return s.rem.Enable()
	case "off":
		s.rem.Disable()
	case "pair":
		_, err := s.rem.StartPairing()
		return err
	case "confirm":
		s.rem.ConfirmPairing(true)
	case "reject":
		s.rem.ConfirmPairing(false)
	case "revoke":
		if cmd.ID == "" {
			return errors.New("revoke: no device given")
		}
		return s.rem.Revoke(cmd.ID)
	case "regen":
		return s.rem.Regenerate()
	default:
		return fmt.Errorf("unknown remote command %q", cmd.Op)
	}
	return nil
}

// closeRemoteForUpgrade closes the sockets before exec, keeping
// remote/active so the new binary enables the server again. Returns
// whether it was on, as Close saw it: an idle-off just before is not
// undone by a failed exec.
func (s *Server) closeRemoteForUpgrade() bool {
	if s.rem == nil {
		return false
	}
	s.remMu.Lock()
	defer s.remMu.Unlock()
	return s.rem.Close()
}

// cliText keeps a name chosen on the phone from driving the terminal that
// prints it.
func cliText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// serveRemoteCLI answers neonmux remote on|off|status|revoke. Pairing
// needs the window (QR code, code confirmation), so it is not offered here.
func (s *Server) serveRemoteCLI(w io.Writer, req Request) {
	if s.rem == nil {
		fmt.Fprintln(w, "error: remote control unavailable: "+s.remErr)
		return
	}
	op := ""
	if len(req.Args) > 0 {
		op = req.Args[0]
	}
	switch op {
	case "on", "off":
		if err := s.remoteOp(RemoteCmd{Op: op}); err != nil {
			fmt.Fprintln(w, "error: "+err.Error())
			return
		}
	case "status":
		s.remoteStatus(w)
	case "devices", "list":
		s.remoteDevices(w)
	case "revoke":
		target := strings.TrimSpace(strings.Join(req.Args[1:], " "))
		id, err := s.findDevice(target)
		if err == nil {
			err = s.remoteOp(RemoteCmd{Op: "revoke", ID: id})
		}
		if err != nil {
			fmt.Fprintln(w, "error: "+err.Error())
			return
		}
	default:
		fmt.Fprintln(w, "error: usage: neonmux remote on|off|status|devices|revoke <device name or id>")
		return
	}
	fmt.Fprintln(w, "ok")
}

// servePush sends `neonmux push [message]` to the phones at once, named after
// the pane it was typed in: an agent saying it is done.
func (s *Server) servePush(w io.Writer, req Request) {
	if s.rem == nil {
		fmt.Fprintln(w, "error: remote control unavailable: "+s.remErr)
		return
	}
	info := remote.SessionInfo{Key: req.Pane}
	for _, si := range (&remoteHost{s: s}).Sessions() {
		if si.Key == req.Pane {
			info = si
			break
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	n, err := s.rem.Push(ctx, info, strings.Join(req.Args, " "))
	if err != nil {
		fmt.Fprintln(w, "error: "+err.Error())
		return
	}
	fmt.Fprintf(w, "sent to %d phone(s)\n", n)
	fmt.Fprintln(w, "ok")
}

func (s *Server) remoteDevices(w io.Writer) {
	st := s.rem.State()
	if len(st.Devices) == 0 {
		fmt.Fprintln(w, "no paired devices")
		return
	}
	fmt.Fprintf(w, "%-34s %-20s %-12s %s\n", "ID", "NAME", "ADDED", "LAST SEEN")
	for _, d := range st.Devices {
		seen := "never"
		if !d.LastSeen.IsZero() {
			seen = d.LastSeen.Format("2006-01-02 15:04")
		}
		fmt.Fprintf(w, "%-34s %-20s %-12s %s\n", cliText(d.ID), cliText(d.Name), d.Added.Format("2006-01-02"), seen)
	}
}

// findDevice finds a device by id, or by a name only one device has.
func (s *Server) findDevice(target string) (string, error) {
	if target == "" {
		return "", errors.New("revoke: give a device name or id (neonmux remote status lists them)")
	}
	devs := s.rem.State().Devices
	var ids []string
	for _, d := range devs {
		if d.ID == target {
			return d.ID, nil
		}
		if d.Name == target {
			ids = append(ids, d.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("no device %q (neonmux remote status lists them)", cliText(target))
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("several devices are named %q, revoke one by id: %s", cliText(target), cliText(strings.Join(ids, ", ")))
}

func (s *Server) remoteStatus(w io.Writer) {
	st := s.rem.State()
	fmt.Fprintf(w, "enabled: %v\n", st.Enabled)
	addrs := "none"
	if len(st.Addrs) > 0 {
		addrs = strings.Join(st.Addrs, ", ")
	}
	fmt.Fprintln(w, "addresses: "+addrs)
	page := fmt.Sprintf("http://127.0.0.1:%d", s.remCfg.PagePort)
	fmt.Fprintln(w, "page: "+page)
	// The page is reached from the phone through tailscale serve, on the
	// HTTPS port 1000 above the local one (8006 -> 9006). The same origin on
	// another target keeps the phones paired.
	target := page
	if sock := s.remCfg.PageSocket(); sock != "" {
		target = "unix:" + sock
	}
	fmt.Fprintf(w, "tailscale: tailscale serve --bg --https=%d %s\n", s.remCfg.PagePort+1000, target)
	fmt.Fprintf(w, "devices: %d\n", len(st.Devices))
	for _, d := range st.Devices {
		seen := "never"
		if !d.LastSeen.IsZero() {
			seen = d.LastSeen.Format("2006-01-02 15:04")
		}
		fmt.Fprintf(w, "  %s  id %s  added %s  last seen %s\n", cliText(d.Name), cliText(d.ID), d.Added.Format("2006-01-02"), seen)
	}
	connected := "none"
	if len(st.Connected) > 0 {
		connected = cliText(strings.Join(st.Connected, ", "))
	}
	fmt.Fprintln(w, "connected: "+connected)
	if st.Err != "" {
		fmt.Fprintln(w, "last error: "+cliText(st.Err))
	}
	// A phone that cannot connect leaves nothing in the log below.
	if n, at, peer := s.rem.Handshakes(); n > 0 {
		fmt.Fprintf(w, "handshakes since the last phone accepted: %d, last at %s from %s\n", n, at.Format("15:04:05"), peer)
	}
	fmt.Fprintln(w, "log:")
	for _, l := range s.rem.Log(10) {
		fmt.Fprintln(w, "  "+cliText(l))
	}
}
