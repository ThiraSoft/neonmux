package server

import (
	"testing"
	"time"
)

// Without a remote, the voice hook's question gets "off" at once.
func TestVoiceWithoutRemote(t *testing.T) {
	_, sock := inProcess(t)
	out, err := cliReq(sock, `{"cmd":"voice","pane":"1"}`, 2*time.Second)
	if err != nil || out != "off\nok\n" {
		t.Fatalf("voice: %q, %v", out, err)
	}
}
