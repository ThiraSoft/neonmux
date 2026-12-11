package remote

import (
	"sync"
	"time"
)

// voiceGrace is how long a device's voice flag outlives its connection: in a
// car the network drops often, and the phone sets the flag again when it
// comes back.
const voiceGrace = 5 * time.Minute

// voiceDevice is the voice state of one phone in car mode.
type voiceDevice struct {
	pane   string
	lostAt time.Time // zero while connected
}

// voiceTurn is the last user message seen on a pane, and whether Claude got
// the voice instruction for it.
type voiceTurn struct {
	id   string
	full bool
}

// voiceRegistry knows which panes are in car mode, by device, and which turns
// of their agent received the voice instruction (the hook said yes).
type voiceRegistry struct {
	now func() time.Time

	mu      sync.Mutex
	devices map[string]*voiceDevice
	armed   map[string]bool // pane -> the hook said yes for its next user message
	turns   map[string]voiceTurn
}

// newVoiceRegistry makes an empty registry; now is the clock (tests pass
// their own).
func newVoiceRegistry(now func() time.Time) *voiceRegistry {
	if now == nil {
		now = time.Now
	}
	return &voiceRegistry{
		now:     now,
		devices: map[string]*voiceDevice{},
		armed:   map[string]bool{},
		turns:   map[string]voiceTurn{},
	}
}

// set puts the device's voice flag on pane (moving it from any other pane)
// or, with on false, takes it off that pane.
func (r *voiceRegistry) set(device, pane string, on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on {
		r.devices[device] = &voiceDevice{pane: pane}
		return
	}
	if d := r.devices[device]; d != nil && d.pane == pane {
		delete(r.devices, device)
	}
}

// lost notes that the device's connection is gone.
func (r *voiceRegistry) lost(device string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.devices[device]; d != nil {
		d.lostAt = r.now()
	}
}

// back notes that the device is connected again.
func (r *voiceRegistry) back(device string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.devices[device]; d != nil {
		d.lostAt = time.Time{}
	}
}

// active says whether a device has its flag on pane, connected or lost for
// less than voiceGrace. A device lost for longer is forgotten.
func (r *voiceRegistry) active(pane string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	on := false
	for id, d := range r.devices {
		if !d.lostAt.IsZero() && now.Sub(d.lostAt) >= voiceGrace {
			delete(r.devices, id)
			continue
		}
		if d.pane == pane {
			on = true
		}
	}
	return on
}

// arm notes that the hook gave the voice instruction for the next user
// message on pane.
func (r *voiceRegistry) arm(pane string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.armed[pane] = true
}

// turn is called when a new user entry shows in pane's transcript: it says
// whether that turn got the voice instruction, and disarms the pane. The same
// entry asked twice gets the same answer.
func (r *voiceRegistry) turn(pane, userEntryID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.turns[pane]; ok && t.id == userEntryID && userEntryID != "" {
		return t.full
	}
	full := r.armed[pane]
	delete(r.armed, pane)
	r.turns[pane] = voiceTurn{id: userEntryID, full: full}
	return full
}

// VoiceAsk answers the voice hook of pane: true if a phone is in car mode on
// it, and then the next user message on pane is a voice turn.
func (r *Remote) VoiceAsk(pane string) bool {
	if r == nil || r.voice == nil || !r.voice.active(pane) {
		return false
	}
	r.voice.arm(pane)
	return true
}
