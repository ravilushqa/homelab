package main

import (
	"bytes"
	"encoding/binary"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestAudioStats(t *testing.T) {
	var out bytes.Buffer
	a := &audioStats{log: slog.New(slog.NewTextHandler(&out, nil))}
	quiet, loud := make([]byte, frameSize), make([]byte, frameSize)
	for i := 0; i < len(loud); i += 2 {
		binary.LittleEndian.PutUint16(loud[i:], 4000)
	}
	now := time.Unix(0, 0)
	feed := func(frame []byte, n int) {
		for range n {
			a.incoming(frame, now)
			now = now.Add(20 * time.Millisecond)
		}
	}
	feed(quiet, 50)
	a.play(16000, now) // one second of the agent
	feed(loud, 100)
	feed(quiet, 50)
	a.done()

	for _, want := range []string{
		`msg="callee speech" at=1 seconds=2 level=4000 over_agent_frames=50`,
		`msg="callee audio" frames=200 audio_seconds=4 wall_seconds=4`,
		`max_gap_ms=20`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s in:\n%s", want, out.String())
		}
	}
}
