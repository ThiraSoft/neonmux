package voice

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Switcher is a Service with several voices, or several transcription models,
// to choose from.
type Switcher interface {
	Labels() []string // of the voices, in order; one or none: no choice
	Label() string    // of the voice in use
	Choose(label string) error

	// The same three for the transcription.
	Transcriptions() []string
	Transcription() string
	ChooseTranscription(label string) error
}

// freeEvery and freeTries are how often, and how many times, gladyss is asked
// to free the card while it still speaks.
const (
	freeEvery = 2 * time.Second
	freeTries = 30

	warmChosenTimeout = 30 * time.Second
)

// Labels are the names of the voices.
func (g *httpService) Labels() []string {
	out := make([]string, len(g.cfg.Voices))
	for i, v := range g.cfg.Voices {
		out[i] = v.Label
	}
	return out
}

// Label is the name of the voice in use, "" without a list of voices.
func (g *httpService) Label() string { return g.voice().Label }

// Transcriptions are the names of the transcription models.
func (g *httpService) Transcriptions() []string {
	out := make([]string, len(g.cfg.Transcriptions))
	for i, t := range g.cfg.Transcriptions {
		out[i] = t.Label
	}
	return out
}

// Transcription is the name of the model in use, "" without a list of them.
func (g *httpService) Transcription() string {
	labels := g.Transcriptions()
	if len(labels) == 0 {
		return ""
	}
	if b, err := os.ReadFile(g.cfg.TranscriptionFile); err == nil && slices.Contains(labels, string(b)) {
		return string(b)
	}
	return labels[0]
}

// voice is the voice in use, with the transcription model in use.
func (g *httpService) voice() Voice {
	v := g.chosenVoice()
	now := g.Transcription()
	for _, t := range g.cfg.Transcriptions {
		if t.Label == now {
			v.STTModel = cmp(t.Model, g.cfg.STTModel)
		}
	}
	return v
}

func (g *httpService) chosenVoice() Voice {
	if len(g.cfg.Voices) == 0 {
		return Voice{Model: g.cfg.Model, Name: g.cfg.Voice, STTModel: g.cfg.STTModel, Options: g.cfg.Options}
	}
	v := g.cfg.Voices[0]
	if b, err := os.ReadFile(g.cfg.ChoiceFile); err == nil {
		if i := g.index(string(b)); i >= 0 {
			v = g.cfg.Voices[i]
		}
	}
	v.STTModel = cmp(v.STTModel, g.cfg.STTModel)
	return v
}

func (g *httpService) index(label string) int {
	return slices.IndexFunc(g.cfg.Voices, func(v Voice) bool { return v.Label == label })
}

// Choose makes the voice called label speak from the next sentence on. It
// also has gladyss give back the card's memory held by models that voice does
// not use: they would else keep it until they have been idle for a while.
func (g *httpService) Choose(label string) error {
	if g.index(label) < 0 {
		return fmt.Errorf("no voice %q in the settings", label)
	}
	return g.choose(g.cfg.ChoiceFile, label)
}

// ChooseTranscription makes the model called label transcribe from the next
// recording on, and frees the card as Choose does.
func (g *httpService) ChooseTranscription(label string) error {
	if !slices.Contains(g.Transcriptions(), label) {
		return fmt.Errorf("no transcription %q in the settings", label)
	}
	return g.choose(g.cfg.TranscriptionFile, label)
}

// choose writes a choice in its file, then has the service follow it.
func (g *httpService) choose(file, label string) error {
	before := g.voice()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(label), 0o600); err != nil {
		return err
	}
	now := g.voice()
	if g.cfg.Provider == Gladyss {
		go g.freeCard(now, freeEvery)
	}
	if now.STTModel != before.STTModel {
		// The next words do not wait for the model to load.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), warmChosenTimeout)
			defer cancel()
			g.Warm(ctx)
		}()
	}
	return nil
}

// unusedByVoice are the gladyss routes that give the card's memory back, for
// the models on the card that v does without.
func unusedByVoice(v Voice) []string {
	var out []string
	if v.Options["engine"] != "qwen" {
		out = append(out, "/engines/qwen/unload")
	}
	if v.STTModel != "voxtral" {
		out = append(out, "/engines/voxtral/unload")
	}
	return out
}

// freeCard asks until gladyss is between two sentences and two recordings, or
// something else than v is chosen. A gladyss without the route, or gone, is
// left alone.
func (g *httpService) freeCard(v Voice, every time.Duration) {
	left := unusedByVoice(v)
	for range freeTries {
		if now := g.voice(); now.Label != v.Label || now.STTModel != v.STTModel {
			return
		}
		left = slices.DeleteFunc(left, func(path string) bool { return !g.askFree(path) })
		if len(left) == 0 {
			return
		}
		time.Sleep(every)
	}
}

// askFree asks once, and says whether to ask again.
func (g *httpService) askFree(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := g.newRequest(ctx, path, bytes.NewReader(nil), "application/json")
	if err != nil {
		return false
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusConflict
}
