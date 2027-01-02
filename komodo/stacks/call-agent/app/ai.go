package main

import "context"

// AI is everything the service asks a model to do. gemini.go is the real one.
type AI interface {
	Plan(ctx context.Context, c *Call) (Plan, float64, error)
	Summarize(ctx context.Context, c *Call, lines []Line) (Summary, float64, error)
	// Callee plays the other side of a simulated call.
	Callee(ctx context.Context, c *Call, lines []Line) (string, float64, error)
	// Live opens a speech-to-speech session with the given system prompt.
	Live(ctx context.Context, system, language string) (LiveSession, error)
}

type LiveSession interface {
	SendAudio(pcm8k []byte) error
	SendText(text string) error
	Respond(id, name string, result map[string]any) error
	// Recv blocks until the next event and returns an error once the session is over.
	Recv() (LiveEvent, error)
	Close() error
}

type ToolCall struct {
	ID, Name string
	Args     map[string]any
}

type LiveEvent struct {
	Audio        []byte // PCM16 mono 24 kHz
	CalleeText   string
	AgentText    string
	Interrupted  bool
	TurnComplete bool
	Tools        []ToolCall
	CostUSD      float64
}
