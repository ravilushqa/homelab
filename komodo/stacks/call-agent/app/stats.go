package main

import (
	"encoding/binary"
	"log/slog"
	"math"
	"time"
)

// audioStats logs how the other side's audio arrived and when the model reacted,
// without any of its content: enough to tell lost audio, a quiet line and a model
// that stops listening apart.
type audioStats struct {
	log   *slog.Logger
	start time.Time // of the first frame

	frames     int
	samples    int
	last       time.Time
	maxGap     time.Duration
	interrupts int

	playEnd time.Time // until when the agent's queued audio plays

	// The current stretch of speech, by loudness.
	from, to time.Time
	sum      float64
	voiced   int
	overlap  int
}

const (
	speechRMS  = 500 // of 32767; telephone noise stays well below
	speechHang = 800 * time.Millisecond
)

func (a *audioStats) offset(t time.Time) float64 {
	return math.Round(t.Sub(a.start).Seconds()*10) / 10
}

// incoming takes one frame of PCM16 8 kHz from the other side.
func (a *audioStats) incoming(pcm []byte, now time.Time) {
	if a.frames == 0 {
		a.start = now
	} else {
		a.maxGap = max(a.maxGap, now.Sub(a.last))
	}
	a.frames++
	a.samples += len(pcm) / 2
	a.last = now

	sum, n := 0.0, len(pcm)/2
	for i := range n {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:])))
		sum += v * v
	}
	rms := math.Sqrt(sum / float64(max(n, 1)))
	if rms >= speechRMS {
		if a.voiced == 0 {
			a.from = now
		}
		a.to, a.sum, a.voiced = now, a.sum+rms, a.voiced+1
		if now.Before(a.playEnd) {
			a.overlap++
		}
	} else if a.voiced > 0 && now.Sub(a.to) > speechHang {
		a.endSpeech()
	}
}

func (a *audioStats) endSpeech() {
	if a.voiced >= 5 { // shorter is a click
		a.log.Info("callee speech", "at", a.offset(a.from), "seconds", math.Round(a.to.Sub(a.from).Seconds()*10)/10,
			"level", int(a.sum/float64(a.voiced)), "over_agent_frames", a.overlap)
	}
	a.sum, a.voiced, a.overlap = 0, 0, 0
}

// play notes audio of the agent queued for the line (PCM16 8 kHz).
func (a *audioStats) play(bytes int, now time.Time) {
	if a.playEnd.Before(now) {
		a.playEnd = now
	}
	a.playEnd = a.playEnd.Add(time.Duration(bytes/2) * time.Second / 8000)
}

func (a *audioStats) interrupted(now time.Time) {
	a.interrupts++
	a.playEnd = time.Time{}
	if a.frames > 0 {
		a.log.Info("model interrupted", "at", a.offset(now))
	}
}

func (a *audioStats) heard(chars int, now time.Time) {
	if a.frames > 0 {
		a.log.Info("model heard", "at", a.offset(now), "chars", chars)
	}
}

// done reports the totals; audio_seconds below wall_seconds means lost audio.
func (a *audioStats) done() {
	if a.frames == 0 {
		return
	}
	a.endSpeech()
	a.log.Info("callee audio", "frames", a.frames, "audio_seconds", math.Round(float64(a.samples)/800)/10,
		"wall_seconds", a.offset(a.last), "max_gap_ms", a.maxGap.Milliseconds(), "interrupts", a.interrupts)
}
