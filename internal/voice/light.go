package voice

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Switcher is a Service with a second, light voice.
type Switcher interface {
	HasLight() bool
	Light() bool
	SetLight(on bool) error
}

// freeEvery and freeTries are how often, and how many times, gladyss is asked
// to free the card while it still speaks.
const (
	freeEvery = 2 * time.Second
	freeTries = 30

	warmChosenTimeout = 30 * time.Second
)

// cardRoutes are the gladyss routes that give the card's memory back: the
// voice's, and the transcription model's.
var cardRoutes = []string{"/engines/qwen/unload", "/engines/voxtral/unload"}

// HasLight says whether the settings give a light voice.
func (g *httpService) HasLight() bool { return len(g.cfg.Light) > 0 && g.cfg.LightFile != "" }

// Light says whether the light voice is the one chosen.
func (g *httpService) Light() bool {
	if !g.HasLight() {
		return false
	}
	_, err := os.Stat(g.cfg.LightFile)
	return err == nil
}

// SetLight chooses the light voice, or the usual one, from the next sentence
// on. Going light also has gladyss give the card's memory back: the voice
// would else keep it until it has been idle for a while.
func (g *httpService) SetLight(on bool) error {
	if !g.HasLight() {
		return errors.New("no voice_light in the settings")
	}
	if !on {
		if err := os.Remove(g.cfg.LightFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		g.warmChosen()
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(g.cfg.LightFile), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(g.cfg.LightFile, nil, 0o600); err != nil {
		return err
	}
	if g.cfg.Provider == Gladyss {
		go g.freeCard(freeEvery)
	}
	g.warmChosen()
	return nil
}

// warmChosen loads the transcription model just chosen, when the two voices
// do not share one, so that the next words do not wait for it.
func (g *httpService) warmChosen() {
	if g.cfg.LightSTTModel == "" || g.cfg.LightSTTModel == g.cfg.STTModel {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), warmChosenTimeout)
		defer cancel()
		g.Warm(ctx)
	}()
}

// sttModel is the transcription model of the voice in use.
func (g *httpService) sttModel() string {
	if g.cfg.LightSTTModel != "" && g.Light() {
		return g.cfg.LightSTTModel
	}
	return g.cfg.STTModel
}

// freeCard asks until gladyss is between two sentences and two recordings, or the usual voice is
// chosen again. A gladyss without the route, or gone, is left alone.
func (g *httpService) freeCard(every time.Duration) {
	left := slices.Clone(cardRoutes)
	for range freeTries {
		if !g.Light() {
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
