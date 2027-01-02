package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"google.golang.org/genai"
)

// Prices are USD per 1M tokens (https://ai.google.dev/gemini-api/docs/pricing).
// TextIn..AudioOut are the live model's, PlanIn/PlanOut the text model's. They
// only drive the estimate and the budget limit.
type Prices struct{ TextIn, TextOut, AudioIn, AudioOut, PlanIn, PlanOut float64 }

type Gemini struct {
	client    *genai.Client
	liveModel string
	textModel string
	voice     string
	prices    Prices
}

func NewGemini(ctx context.Context, key, liveModel, textModel, voice string, p Prices) (*Gemini, error) {
	// The SDK defaults to v1, which has no Live endpoint: the handshake gets a 404.
	client, err := genai.NewClient(ctx, &genai.ClientConfig{APIKey: key, Backend: genai.BackendGeminiAPI,
		HTTPOptions: genai.HTTPOptions{APIVersion: "v1beta"}})
	if err != nil {
		return nil, err
	}
	return &Gemini{client: client, liveModel: liveModel, textModel: textModel, voice: voice, prices: p}, nil
}

func (g *Gemini) cost(u *genai.UsageMetadata) float64 {
	if u == nil {
		return 0
	}
	sum := func(details []*genai.ModalityTokenCount, total int32, text, audio float64) float64 {
		if len(details) == 0 {
			return float64(total) * audio // unknown split: assume the expensive one
		}
		c := 0.0
		for _, d := range details {
			if d.Modality == genai.MediaModalityAudio {
				c += float64(d.TokenCount) * audio
			} else {
				c += float64(d.TokenCount) * text
			}
		}
		return c
	}
	in := sum(u.PromptTokensDetails, u.PromptTokenCount, g.prices.TextIn, g.prices.AudioIn)
	out := sum(u.ResponseTokensDetails, u.ResponseTokenCount, g.prices.TextOut, g.prices.AudioOut)
	return (in + out + float64(u.ThoughtsTokenCount)*g.prices.TextOut) / 1e6
}

func (g *Gemini) generate(ctx context.Context, system, user string, schema *genai.Schema) (string, float64, error) {
	cfg := &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText(system, genai.RoleUser)}
	if schema != nil {
		cfg.ResponseMIMEType = "application/json"
		cfg.ResponseSchema = schema
	}
	resp, err := g.client.Models.GenerateContent(ctx, g.textModel, genai.Text(user), cfg)
	if err != nil {
		return "", 0, fmt.Errorf("gemini: %w", err)
	}
	cost := 0.0
	if u := resp.UsageMetadata; u != nil {
		cost = (float64(u.PromptTokenCount)*g.prices.PlanIn + float64(u.CandidatesTokenCount+u.ThoughtsTokenCount)*g.prices.PlanOut) / 1e6
	}
	return strings.TrimSpace(resp.Text()), cost, nil
}

func object(props map[string]*genai.Schema) *genai.Schema {
	req := make([]string, 0, len(props))
	for k := range props {
		req = append(req, k)
	}
	return &genai.Schema{Type: genai.TypeObject, Properties: props, Required: req}
}

var (
	str  = &genai.Schema{Type: genai.TypeString}
	strs = &genai.Schema{Type: genai.TypeArray, Items: str}
)

func (g *Gemini) Plan(ctx context.Context, c *Call) (Plan, float64, error) {
	var p Plan
	text, cost, err := g.generate(ctx, planPrompt, taskBrief(c),
		object(map[string]*genai.Schema{"goal": str, "opening": str, "steps": strs, "questions": strs}))
	if err != nil {
		return p, cost, err
	}
	return p, cost, json.Unmarshal([]byte(text), &p)
}

func (g *Gemini) Summarize(ctx context.Context, c *Call, lines []Line) (Summary, float64, error) {
	var s Summary
	outcome := &genai.Schema{Type: genai.TypeString, Enum: []string{"success", "partial", "failed"}}
	text, cost, err := g.generate(ctx, summaryPrompt, taskBrief(c)+"\nDate of the call: "+callDate(c.CreatedAt)+"\n\nTranscript:\n"+renderLines(lines),
		object(map[string]*genai.Schema{"outcome": outcome, "done": str, "answers": strs, "agreements": strs,
			"deadlines": strs, "next_actions": strs, "open_questions": strs}))
	if err != nil {
		return s, cost, err
	}
	return s, cost, json.Unmarshal([]byte(text), &s)
}

func (g *Gemini) Callee(ctx context.Context, c *Call, lines []Line) (string, float64, error) {
	return g.generate(ctx, calleePrompt+"\nLanguage: "+c.Language,
		"The caller's topic: "+c.Task+"\n\nConversation so far:\n"+renderLines(lines)+"\nYour next reply:", nil)
}

func (g *Gemini) Live(ctx context.Context, system, language string) (LiveSession, error) {
	digits := &genai.Schema{Type: genai.TypeString, Description: "Keys to press: 0-9, * and #"}
	boolean := &genai.Schema{Type: genai.TypeBoolean}
	fn := func(name, desc string, props map[string]*genai.Schema) *genai.FunctionDeclaration {
		// Blocking: the model waits for the result (consent must be recorded before it goes on).
		return &genai.FunctionDeclaration{Name: name, Description: desc, Parameters: object(props), Behavior: genai.BehaviorBlocking}
	}
	session, err := g.client.Live.Connect(ctx, g.liveModel, &genai.LiveConnectConfig{
		ResponseModalities: []genai.Modality{genai.ModalityAudio},
		SystemInstruction:  genai.NewContentFromText(system, genai.RoleUser),
		// Without a hint the language of narrow-band telephone audio is guessed.
		InputAudioTranscription:  &genai.AudioTranscriptionConfig{LanguageCodes: []string{locales[language]}},
		OutputAudioTranscription: &genai.AudioTranscriptionConfig{},
		SpeechConfig: &genai.SpeechConfig{VoiceConfig: &genai.VoiceConfig{
			PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{VoiceName: g.voice}}},
		// Let people pause inside a sentence before the model takes its turn.
		RealtimeInputConfig: &genai.RealtimeInputConfig{AutomaticActivityDetection: &genai.AutomaticActivityDetection{
			EndOfSpeechSensitivity: genai.EndSensitivityLow, SilenceDurationMs: genai.Ptr[int32](800)}},
		ContextWindowCompression: &genai.ContextWindowCompressionConfig{SlidingWindow: &genai.SlidingWindow{}},
		Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{
			fn("record_consent", "Record the other person's answer to whether the conversation may be transcribed and saved.", map[string]*genai.Schema{"granted": boolean}),
			fn("send_dtmf", "Press keys in a phone menu (IVR).", map[string]*genai.Schema{"digits": digits}),
			fn("set_on_hold", "Report that you are waiting in a queue (true) or that a person is back (false).", map[string]*genai.Schema{"on_hold": boolean}),
			fn("ask_owner", "Ask the person you act for to decide or to supply a missing fact. Tell the other side to wait first.", map[string]*genai.Schema{"question": str}),
			fn("end_call", "Hang up after saying goodbye.", map[string]*genai.Schema{"reason": str}),
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("gemini live (%s, %s): %w", g.liveModel, language, err)
	}
	return &geminiSession{s: session, g: g}, nil
}

type geminiSession struct {
	s *genai.Session
	g *Gemini
}

func (l *geminiSession) SendAudio(pcm []byte) error {
	return l.s.SendRealtimeInput(genai.LiveRealtimeInput{Audio: &genai.Blob{Data: pcm, MIMEType: "audio/pcm;rate=8000"}})
}

func (l *geminiSession) SendText(text string) error {
	return l.s.SendRealtimeInput(genai.LiveRealtimeInput{Text: text})
}

func (l *geminiSession) Respond(id, name string, result map[string]any) error {
	return l.s.SendToolResponse(genai.LiveToolResponseInput{FunctionResponses: []*genai.FunctionResponse{{ID: id, Name: name, Response: result}}})
}

func (l *geminiSession) Recv() (LiveEvent, error) {
	var ev LiveEvent
	msg, err := l.s.Receive()
	if err != nil {
		return ev, err
	}
	ev.CostUSD = l.g.cost(msg.UsageMetadata)
	if c := msg.ServerContent; c != nil {
		ev.Interrupted, ev.TurnComplete = c.Interrupted, c.TurnComplete
		if c.InputTranscription != nil {
			ev.CalleeText = c.InputTranscription.Text
		}
		if c.OutputTranscription != nil {
			ev.AgentText = c.OutputTranscription.Text
		}
		if c.ModelTurn != nil {
			for _, p := range c.ModelTurn.Parts {
				if p.InlineData != nil {
					ev.Audio = append(ev.Audio, p.InlineData.Data...)
				}
			}
		}
	}
	if msg.ToolCall != nil {
		for _, f := range msg.ToolCall.FunctionCalls {
			ev.Tools = append(ev.Tools, ToolCall{ID: f.ID, Name: f.Name, Args: f.Args})
		}
	}
	return ev, nil
}

func (l *geminiSession) Close() error { return l.s.Close() }

// CheckLive opens a Live session with the real setup message and waits for the
// model to speak, so that a wrong key, model or config shows up in the log at
// start-up and not in the first call.
func CheckLive(ctx context.Context, ai AI) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	live, err := ai.Live(ctx, "This is a connection test. Answer with one word.", "de")
	if err != nil {
		return err
	}
	defer live.Close()
	defer context.AfterFunc(ctx, func() { _ = live.Close() })() // Recv takes no context
	if err := live.SendText("Sag OK."); err != nil {
		return err
	}
	for {
		ev, err := live.Recv()
		if err != nil {
			return err
		}
		if len(ev.Audio) > 0 {
			return nil
		}
	}
}
