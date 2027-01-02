package main

import "context"

type LegEventKind int

const (
	LegRinging LegEventKind = iota
	LegAnswered
	LegAudio // PCM16 8 kHz
	LegDTMF
	LegText // simulated calls only
	LegHangup
)

type LegEvent struct {
	Kind  LegEventKind
	Audio []byte
	Text  string
}

// Leg is the far side of a call: the phone network or a simulation of it.
type Leg interface {
	Events() <-chan LegEvent
	Play(pcm8k []byte)
	Flush() // drop queued audio (the other side interrupted)
	SendDTMF(digits string) error
	Hangup()
}

type Dialer interface {
	Dial(ctx context.Context, c *Call) (Leg, error)
}
