package remote

import (
	"testing"
	"time"
)

// fakeClock is a time the test moves by hand.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newFakeClock() *fakeClock           { return &fakeClock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)} }

func TestVoiceActive(t *testing.T) {
	r := newVoiceRegistry(newFakeClock().now)
	if r.active("p") {
		t.Fatal("active before any set")
	}
	r.set("d1", "p", true)
	if !r.active("p") {
		t.Fatal("not active after set")
	}
	r.set("d1", "q", true)
	if r.active("p") || !r.active("q") {
		t.Fatal("the device's flag did not move from p to q")
	}
	r.set("d1", "q", false)
	if r.active("q") {
		t.Fatal("still active after off")
	}
}

func TestVoiceGrace(t *testing.T) {
	c := newFakeClock()
	r := newVoiceRegistry(c.now)
	r.set("d1", "p", true)
	r.lost("d1")
	c.add(4*time.Minute + 59*time.Second)
	if !r.active("p") {
		t.Fatal("inactive within the grace")
	}
	c.add(2 * time.Second)
	if r.active("p") {
		t.Fatal("active after the grace")
	}

	r.set("d2", "p", true)
	r.lost("d2")
	c.add(4 * time.Minute)
	r.back("d2")
	c.add(10 * time.Minute)
	if !r.active("p") {
		t.Fatal("inactive after back")
	}
}

func TestVoiceTwoDevices(t *testing.T) {
	r := newVoiceRegistry(newFakeClock().now)
	r.set("d1", "p", true)
	r.set("d2", "p", true)
	r.set("d1", "p", false)
	if !r.active("p") {
		t.Fatal("d2 still on p, yet inactive")
	}
}

func TestVoiceOffOtherPane(t *testing.T) {
	r := newVoiceRegistry(newFakeClock().now)
	r.set("d1", "p", true)
	r.set("d1", "q", false) // an off for a pane the device is not on
	if !r.active("p") {
		t.Fatal("an off for q dropped p")
	}
}

func TestVoiceTurn(t *testing.T) {
	r := newVoiceRegistry(newFakeClock().now)
	r.arm("p")
	if !r.turn("p", "u1") {
		t.Fatal("armed turn not full")
	}
	if r.turn("p", "u2") {
		t.Fatal("arm lasted two turns")
	}
}

func TestVoiceTurnWithoutArm(t *testing.T) {
	r := newVoiceRegistry(newFakeClock().now)
	if r.turn("p", "u1") {
		t.Fatal("unarmed turn full")
	}
}

func TestVoiceAsk(t *testing.T) {
	rem := &Remote{voice: newVoiceRegistry(newFakeClock().now)}
	if rem.VoiceAsk("p") {
		t.Fatal("inactive pane said yes")
	}
	if rem.voice.turn("p", "u1") {
		t.Fatal("inactive pane armed")
	}
	rem.voice.set("d1", "p", true)
	if !rem.VoiceAsk("p") {
		t.Fatal("active pane said no")
	}
	if !rem.voice.turn("p", "u2") {
		t.Fatal("the next turn is not full")
	}
}
