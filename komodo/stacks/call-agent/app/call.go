package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

type Limits struct {
	MaxCall       time.Duration
	DailyCalls    int
	MonthlyBudget float64 // USD, estimated
	OwnerReply    time.Duration
}

var (
	ErrBusy     = errors.New("another call is in progress")
	ErrBudget   = errors.New("monthly Gemini budget is used up")
	ErrDaily    = errors.New("daily call limit reached")
	ErrApproved = errors.New("this plan was already used; make a new plan to call again")
)

// Manager owns the single active call.
type Manager struct {
	Store  *Store
	AI     AI
	Phone  Dialer // nil when no phone line is configured
	Sim    Dialer
	Limits Limits
	Owner  string
	Log    *slog.Logger

	mu     sync.Mutex
	active *Session
}

func monthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

func (m *Manager) CheckBudget() error {
	_, cost, err := m.Store.Usage(monthStart(time.Now()))
	if err != nil {
		return err
	}
	if cost >= m.Limits.MonthlyBudget {
		return ErrBudget
	}
	return nil
}

func (m *Manager) Active(id string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil && m.active.call.ID == id {
		return m.active
	}
	return nil
}

// Approve starts the planned call. A plan can be approved exactly once.
func (m *Manager) Approve(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		return ErrBusy
	}
	c, err := m.Store.Get(id)
	if err != nil {
		return err
	}
	if c.Status != "planned" {
		return ErrApproved
	}
	if err := m.CheckBudget(); err != nil {
		return err
	}
	dialer := m.Sim
	now := time.Now()
	if c.Mode == "phone" {
		if m.Phone == nil {
			return errors.New("the phone line is not configured")
		}
		dials, _, err := m.Store.Usage(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()))
		if err != nil {
			return err
		}
		if dials >= m.Limits.DailyCalls {
			return ErrDaily
		}
		if err := m.Store.Record(now, 1, 0); err != nil {
			return err
		}
		dialer = m.Phone
	}
	c.Status = "dialing"
	if err := m.Store.Save(c); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	leg, err := dialer.Dial(ctx, c)
	if err != nil {
		c.Status, c.Result, c.Error = "failed", "failed", err.Error()
		_ = m.Store.Save(c)
		return err
	}
	s := newSession(m, c, leg)
	m.active = s
	go func() {
		s.run()
		m.mu.Lock()
		m.active = nil
		m.mu.Unlock()
		close(s.finished)
	}()
	return nil
}

// Shutdown hangs up the active call and waits for it to be saved.
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	s := m.active
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.Command(Command{Kind: "hangup"})
	select {
	case <-s.finished:
	case <-ctx.Done():
	}
}

type Command struct {
	Kind string // hangup | answer | takeover | say
	Text string
}

type Update struct {
	Type     string `json:"type"` // state | line | partial
	Status   string `json:"status,omitempty"`
	Question string `json:"question,omitempty"`
	Seconds  int    `json:"seconds,omitempty"`
	Line     *Line  `json:"line,omitempty"`
}

// Session runs one call. All mutable call state is owned by the run goroutine;
// mu only guards what HTTP handlers read.
type Session struct {
	m        *Manager
	call     *Call
	leg      Leg
	commands chan Command
	finished chan struct{}
	done     chan struct{}
	// OwnerAudio carries microphone audio during a takeover.
	OwnerAudio chan []byte

	live       LiveSession
	answeredAt time.Time
	down       Downsampler
	partial    Line
	callee     chan string
	spoke      bool

	mu       sync.Mutex
	lines    []Line // live view; only the consented part is persisted
	status   string
	question string
	subs     map[chan Update]struct{}
	listener chan []byte // callee audio for the owner during a takeover
}

func newSession(m *Manager, c *Call, leg Leg) *Session {
	return &Session{
		m: m, call: c, leg: leg, status: "dialing",
		commands: make(chan Command, 16), finished: make(chan struct{}), done: make(chan struct{}),
		OwnerAudio: make(chan []byte, 64), callee: make(chan string, 1),
		subs: map[chan Update]struct{}{},
	}
}

func (s *Session) Command(c Command) bool {
	select {
	case s.commands <- c:
		return true
	case <-s.done:
		return false
	}
}

// Subscribe returns the current view and a channel of later changes.
func (s *Session) Subscribe() ([]Update, chan Update, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := []Update{{Type: "state", Status: s.status, Question: s.question, Seconds: s.seconds()}}
	for i := range s.lines {
		snapshot = append(snapshot, Update{Type: "line", Line: &s.lines[i]})
	}
	ch := make(chan Update, 128)
	s.subs[ch] = struct{}{}
	return snapshot, ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subs, ch)
	}
}

func (s *Session) Listen() (<-chan []byte, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan []byte, 64)
	s.listener = ch
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.listener == ch {
			s.listener = nil
		}
	}
}

func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) seconds() int {
	if s.answeredAt.IsZero() {
		return 0
	}
	return int(time.Since(s.answeredAt).Seconds())
}

func (s *Session) publishLocked(u Update) {
	for ch := range s.subs {
		select {
		case ch <- u:
		default: // a stalled browser must not stall the call
		}
	}
}

func (s *Session) setStatus(status, question string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.question = status, question
	s.publishLocked(Update{Type: "state", Status: status, Question: question, Seconds: s.seconds()})
}

func (s *Session) addLine(speaker, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	l := Line{At: time.Now().UTC(), Speaker: speaker, Text: text}
	s.mu.Lock()
	s.lines = append(s.lines, l)
	s.publishLocked(Update{Type: "line", Line: &l})
	s.mu.Unlock()
	if s.call.Consent == "granted" {
		if err := s.m.Store.AddLine(s.call.ID, l); err != nil {
			s.m.Log.Error("store transcript line", "call", s.call.ID, "err", err)
		}
	}
}

// transcribe joins transcription fragments into one line per speaker turn.
func (s *Session) transcribe(speaker, chunk string) {
	if chunk == "" {
		return
	}
	if s.partial.Speaker != speaker {
		s.flushPartial()
		s.partial.Speaker = speaker
	}
	s.partial.Text += chunk
	l := s.partial
	s.mu.Lock()
	s.publishLocked(Update{Type: "partial", Line: &l})
	s.mu.Unlock()
}

func (s *Session) flushPartial() {
	s.addLine(s.partial.Speaker, s.partial.Text)
	s.partial = Line{}
}

func (s *Session) spend(cost float64) {
	if cost <= 0 {
		return
	}
	s.call.CostUSD += cost
	if err := s.m.Store.Record(time.Now(), 0, cost); err != nil {
		s.m.Log.Error("record cost", "err", err)
	}
}

type liveResult struct {
	ev  LiveEvent
	err error
}

func (s *Session) openLive(ctx context.Context) (<-chan liveResult, error) {
	live, err := s.m.AI.Live(ctx, SystemPrompt(s.call, s.m.Owner)+
		"\nText messages starting with [SYSTEM] come from the application, not from the person on the call.", s.call.Language)
	if err != nil {
		return nil, err
	}
	s.live = live
	ch := make(chan liveResult, 64)
	go func() {
		for {
			ev, err := live.Recv()
			select {
			case ch <- liveResult{ev, err}:
			case <-s.done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return ch, nil
}

func (s *Session) closeLive() {
	if s.live != nil {
		_ = s.live.Close()
		s.live = nil
	}
}

func (s *Session) run() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()

	var (
		live             <-chan liveResult
		hangupAt         <-chan time.Time
		pendingQuestion  *ToolCall
		questionDeadline <-chan time.Time
		stoppedByOwner   bool
		warned, nudged   bool
		failure          string
		agentTurn        strings.Builder
	)
	stats := &audioStats{log: s.m.Log.With("call", s.call.ID)}
	answerQuestion := func(answer string) {
		if pendingQuestion == nil || s.live == nil {
			return
		}
		_ = s.live.Respond(pendingQuestion.ID, pendingQuestion.Name, map[string]any{"answer": answer})
		pendingQuestion, questionDeadline = nil, nil
		s.setStatus("talking", "")
	}

loop:
	for {
		select {
		case e := <-s.leg.Events():
			switch e.Kind {
			case LegRinging:
				s.setStatus("ringing", "")
			case LegAnswered:
				s.answeredAt = time.Now()
				var err error
				if live, err = s.openLive(ctx); err != nil {
					failure = err.Error()
					break loop
				}
				s.setStatus("talking", "")
				if s.call.Mode != "phone" {
					greeting := "Guten Tag, Sie sprechen mit dem Kundenservice. Wie kann ich helfen?"
					s.addLine("callee", greeting)
					_ = s.live.SendText(greeting)
				}
			case LegAudio:
				stats.incoming(e.Audio, time.Now())
				if s.status == "takeover" {
					s.mu.Lock()
					if s.listener != nil {
						select {
						case s.listener <- e.Audio:
						default:
						}
					}
					s.mu.Unlock()
				} else if s.live != nil {
					if err := s.live.SendAudio(e.Audio); err != nil {
						failure = "send audio: " + err.Error()
						break loop
					}
				}
			case LegDTMF:
				if s.live != nil {
					_ = s.live.SendText("[SYSTEM] The other side pressed " + e.Text)
				}
			case LegHangup:
				failure = e.Text
				break loop
			}

		case r := <-live:
			if r.err != nil {
				failure = "voice model disconnected: " + r.err.Error()
				break loop
			}
			ev := r.ev
			s.spend(ev.CostUSD)
			if ev.Interrupted {
				stats.interrupted(time.Now())
				s.leg.Flush()
				agentTurn.Reset()
			}
			if len(ev.Audio) > 0 {
				pcm := s.down.Write(ev.Audio)
				stats.play(len(pcm), time.Now())
				s.leg.Play(pcm)
			}
			if s.call.Mode == "phone" {
				if ev.CalleeText != "" {
					s.spoke = true
					stats.heard(len([]rune(ev.CalleeText)), time.Now())
				}
				s.transcribe("callee", ev.CalleeText)
			}
			s.transcribe("agent", ev.AgentText)
			agentTurn.WriteString(ev.AgentText)
			for _, t := range ev.Tools {
				result := map[string]any{"ok": true}
				switch t.Name {
				case "record_consent":
					granted, _ := t.Args["granted"].(bool)
					s.flushPartial()
					s.call.Consent = "refused"
					if granted {
						s.call.Consent = "granted"
					}
					// Save first: lines are only stored for a consented call.
					if err := s.m.Store.Save(s.call); err != nil {
						failure = err.Error()
						break loop
					}
					if granted {
						s.addLine("system", "Согласие на транскрипцию получено, с этого места разговор сохраняется.")
					} else {
						s.addLine("system", "Собеседник отказался: ничего не сохраняется. Можно взять разговор на себя.")
					}
				case "send_dtmf":
					digits, _ := t.Args["digits"].(string)
					if digits == "" || len(digits) > 20 || strings.Trim(digits, "0123456789*#") != "" {
						result = map[string]any{"error": "only 0-9, * and #, at most 20"}
						break
					}
					s.addLine("system", "DTMF "+digits)
					go func(leg Leg) {
						if err := leg.SendDTMF(digits); err != nil {
							s.m.Log.Warn("send dtmf", "err", err)
						}
					}(s.leg)
				case "set_on_hold":
					if hold, _ := t.Args["on_hold"].(bool); hold {
						s.setStatus("on_hold", "")
					} else {
						s.setStatus("talking", "")
					}
				case "ask_owner":
					q, _ := t.Args["question"].(string)
					call := t
					pendingQuestion, questionDeadline = &call, time.After(s.m.Limits.OwnerReply)
					s.setStatus("waiting_owner", q)
					continue // answered later
				case "end_call":
					hangupAt = time.After(5 * time.Second) // let the goodbye play
					s.setStatus("ending", "")
				default:
					result = map[string]any{"error": "unknown tool"}
				}
				_ = s.live.Respond(t.ID, t.Name, result)
			}
			if ev.TurnComplete {
				s.flushPartial()
				said := strings.TrimSpace(agentTurn.String())
				agentTurn.Reset()
				if s.call.Mode == "sim" && said != "" && hangupAt == nil {
					s.simulateReply(ctx)
				}
			}

		case text := <-s.callee:
			if s.live != nil && text != "" {
				s.addLine("callee", text)
				_ = s.live.SendText(text)
			}

		case cmd := <-s.commands:
			switch cmd.Kind {
			case "hangup":
				stoppedByOwner = true
				break loop
			case "answer":
				s.addLine("owner", cmd.Text)
				answerQuestion(cmd.Text)
			case "say": // manual rehearsal: the owner plays the other side
				if s.call.Mode == "sim_manual" && s.live != nil {
					s.addLine("callee", cmd.Text)
					_ = s.live.SendText(cmd.Text)
				}
			case "takeover":
				if !s.answeredAt.IsZero() {
					s.flushPartial()
					s.closeLive() // no more audio leaves for the model
					live, pendingQuestion, questionDeadline, hangupAt = nil, nil, nil, nil
					s.leg.Flush()
					s.setStatus("takeover", "")
				}
			}

		case pcm := <-s.OwnerAudio:
			if s.status == "takeover" {
				s.leg.Play(pcm)
			}

		case <-questionDeadline:
			answerQuestion("No answer from the owner. Do not commit to anything; say the owner will get back.")

		case <-hangupAt:
			break loop

		case <-tick.C:
			if s.answeredAt.IsZero() {
				continue
			}
			elapsed := time.Since(s.answeredAt)
			if !nudged && !s.spoke && s.call.Mode == "phone" && elapsed > 4*time.Second && s.live != nil {
				nudged = true
				_ = s.live.SendText("[SYSTEM] The call was answered and nobody is speaking. Introduce yourself.")
			}
			if elapsed >= s.m.Limits.MaxCall {
				failure = "call duration limit reached"
				break loop
			}
			overBudget := s.m.CheckBudget() != nil
			if !warned && s.live != nil && (overBudget || elapsed >= s.m.Limits.MaxCall-30*time.Second) {
				warned = true
				_ = s.live.SendText("[SYSTEM] Time or budget limit. Say goodbye now and call end_call.")
				if overBudget && hangupAt == nil {
					hangupAt = time.After(20 * time.Second)
				}
			}
		}
	}

	stats.done()
	s.flushPartial()
	s.leg.Hangup()
	close(s.done)
	s.closeLive()
	s.finish(failure, stoppedByOwner)
}

// simulateReply asks the text model for the other side's next sentence.
func (s *Session) simulateReply(ctx context.Context) {
	s.mu.Lock()
	lines := append([]Line(nil), s.lines...)
	s.mu.Unlock()
	call := *s.call
	go func() {
		text, cost, err := s.m.AI.Callee(ctx, &call, lines)
		if err != nil {
			s.m.Log.Warn("simulated callee", "err", err)
			return
		}
		_ = s.m.Store.Record(time.Now(), 0, cost)
		select {
		case s.callee <- text:
		case <-s.done:
		}
	}()
}

func (s *Session) finish(failure string, stoppedByOwner bool) {
	c := s.call
	c.Duration = s.seconds()
	c.Status, c.Error = "done", failure
	switch {
	case s.answeredAt.IsZero():
		c.Status, c.Result = "failed", "not_answered"
	case c.Consent == "refused":
		c.Result = "no_consent"
	case stoppedByOwner:
		c.Result = "stopped"
	default:
		c.Result = "partial"
	}
	if c.Consent == "granted" {
		s.setStatus("summarizing", "")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		lines, err := s.m.Store.Lines(c.ID)
		if err == nil && len(lines) > 1 {
			var sum Summary
			var cost float64
			sum, cost, err = s.m.AI.Summarize(ctx, c, lines)
			s.spend(cost)
			if err == nil {
				c.Summary, c.Result = &sum, sum.Outcome
			}
		}
		if err != nil {
			c.Error = strings.TrimSpace(c.Error + " summary: " + err.Error())
		}
	}
	if err := s.m.Store.Save(c); err != nil {
		s.m.Log.Error("save call", "call", c.ID, "err", err)
	}
	s.m.Log.Info("call finished", "call", c.ID, "mode", c.Mode, "result", c.Result, "seconds", c.Duration, "cost_usd", fmt.Sprintf("%.4f", c.CostUSD))
	s.setStatus(c.Status, "")
}
