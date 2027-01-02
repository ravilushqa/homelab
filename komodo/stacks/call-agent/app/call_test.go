package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeAI struct{ live *fakeLive }

func (f *fakeAI) Plan(context.Context, *Call) (Plan, float64, error) {
	return Plan{Goal: "goal", Steps: []string{"ask"}}, 0.001, nil
}
func (f *fakeAI) Summarize(context.Context, *Call, []Line) (Summary, float64, error) {
	return Summary{Outcome: "success", Done: "done", Agreements: []string{"Friday"}}, 0.001, nil
}
func (f *fakeAI) Callee(context.Context, *Call, []Line) (string, float64, error) {
	return "Ja, natürlich.", 0, nil
}
func (f *fakeAI) Live(context.Context, string, string) (LiveSession, error) { return f.live, nil }

type fakeLive struct {
	events chan LiveEvent
	closed chan struct{}
	once   sync.Once

	mu        sync.Mutex
	audio     int
	texts     []string
	responses []map[string]any
}

func newFakeLive() *fakeLive {
	return &fakeLive{events: make(chan LiveEvent), closed: make(chan struct{})}
}
func (f *fakeLive) SendAudio(p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audio += len(p)
	return nil
}
func (f *fakeLive) SendText(t string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.texts = append(f.texts, t)
	return nil
}
func (f *fakeLive) Respond(_, _ string, r map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses = append(f.responses, r)
	return nil
}
func (f *fakeLive) Recv() (LiveEvent, error) {
	select {
	case e := <-f.events:
		return e, nil
	case <-f.closed:
		return LiveEvent{}, io.EOF
	}
}
func (f *fakeLive) Close() error { f.once.Do(func() { close(f.closed) }); return nil }
func (f *fakeLive) audioBytes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.audio
}

type fakeLeg struct {
	events chan LegEvent

	mu      sync.Mutex
	played  int
	flushed int
	dtmf    string
	hungUp  bool
}

func newFakeLeg() *fakeLeg { return &fakeLeg{events: make(chan LegEvent)} }

func (l *fakeLeg) Dial(context.Context, *Call) (Leg, error) { return l, nil }
func (l *fakeLeg) Events() <-chan LegEvent                  { return l.events }
func (l *fakeLeg) Play(p []byte)                            { l.mu.Lock(); l.played += len(p); l.mu.Unlock() }
func (l *fakeLeg) Flush()                                   { l.mu.Lock(); l.flushed++; l.mu.Unlock() }
func (l *fakeLeg) SendDTMF(d string) error                  { l.mu.Lock(); l.dtmf += d; l.mu.Unlock(); return nil }
func (l *fakeLeg) Hangup()                                  { l.mu.Lock(); l.hungUp = true; l.mu.Unlock() }

func testManager(t *testing.T) (*Manager, *fakeLive, *fakeLeg) {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	live, leg := newFakeLive(), newFakeLeg()
	m := &Manager{Store: store, AI: &fakeAI{live}, Phone: leg, Sim: SimDialer{}, Owner: "Max",
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Limits: Limits{MaxCall: time.Minute, DailyCalls: 2, MonthlyBudget: 1, OwnerReply: time.Minute}}
	return m, live, leg
}

func planned(t *testing.T, m *Manager, id string) {
	t.Helper()
	err := m.Store.Save(&Call{ID: id, CreatedAt: time.Now(), Mode: "phone", Number: "+49301234567", Task: "t", Language: "de", Status: "planned"})
	if err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 300 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

func start(t *testing.T) (*Manager, *fakeLive, *fakeLeg, *Session) {
	t.Helper()
	m, live, leg := testManager(t)
	planned(t, m, "a")
	if err := m.Approve("a"); err != nil {
		t.Fatal(err)
	}
	s := m.Active("a")
	leg.events <- LegEvent{Kind: LegRinging}
	leg.events <- LegEvent{Kind: LegAnswered}
	return m, live, leg, s
}

func tool(name string, args map[string]any) LiveEvent {
	return LiveEvent{Tools: []ToolCall{{ID: "1", Name: name, Args: args}}}
}

func TestCallWithConsent(t *testing.T) {
	m, live, leg, s := start(t)
	leg.events <- LegEvent{Kind: LegAudio, Audio: make([]byte, frameSize)}
	live.events <- LiveEvent{AgentText: "Hallo, ich bin ein KI-Assistent.", Audio: make([]byte, 4800), TurnComplete: true}
	live.events <- tool("record_consent", map[string]any{"granted": true})
	live.events <- LiveEvent{CalleeText: "Freitag um zehn.", TurnComplete: true}
	live.events <- LiveEvent{Interrupted: true}
	live.events <- tool("set_on_hold", map[string]any{"on_hold": true})
	live.events <- tool("send_dtmf", map[string]any{"digits": "1#"})
	live.events <- tool("send_dtmf", map[string]any{"digits": "1;rm"})
	live.events <- tool("ask_owner", map[string]any{"question": "Kundennummer?"})
	waitFor(t, "question", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.status == "waiting_owner"
	})
	if !s.Command(Command{Kind: "answer", Text: "123"}) {
		t.Fatal("command rejected")
	}
	waitFor(t, "owner answer", func() bool {
		live.mu.Lock()
		defer live.mu.Unlock()
		return len(live.responses) == 5
	})
	leg.events <- LegEvent{Kind: LegHangup}
	<-s.finished

	c, err := m.Store.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != "done" || c.Result != "success" || c.Summary == nil || c.Consent != "granted" {
		t.Fatalf("call: %+v", c)
	}
	lines, _ := m.Store.Lines("a")
	all := renderLines(lines)
	if strings.Contains(all, "KI-Assistent") {
		t.Error("speech before consent was stored")
	}
	for _, want := range []string{"Freitag", "DTMF 1#", "owner: 123"} {
		if !strings.Contains(all, want) {
			t.Errorf("transcript lacks %q:\n%s", want, all)
		}
	}
	leg.mu.Lock()
	defer leg.mu.Unlock()
	if leg.flushed == 0 || leg.played == 0 || leg.dtmf != "1#" || !leg.hungUp || live.audioBytes() != frameSize {
		t.Errorf("leg: %+v", leg)
	}
}

func TestRefusedConsentStoresNothingAndTakeover(t *testing.T) {
	m, live, leg, s := start(t)
	live.events <- LiveEvent{AgentText: "Darf ich mitschreiben?", TurnComplete: true}
	live.events <- tool("record_consent", map[string]any{"granted": false})
	live.events <- LiveEvent{CalleeText: "Nein.", TurnComplete: true}
	waitFor(t, "refusal recorded", func() bool {
		c, err := m.Store.Get("a")
		return err == nil && c.Consent == "refused"
	})
	s.Command(Command{Kind: "takeover"})
	waitFor(t, "takeover", func() bool {
		select {
		case <-live.closed:
			return true
		default:
			return false
		}
	})
	leg.events <- LegEvent{Kind: LegAudio, Audio: make([]byte, frameSize)}
	s.OwnerAudio <- make([]byte, frameSize)
	s.Command(Command{Kind: "hangup"})
	<-s.finished
	if live.audioBytes() != 0 {
		t.Error("audio reached the model after takeover")
	}
	lines, _ := m.Store.Lines("a")
	c, _ := m.Store.Get("a")
	if len(lines) != 0 || c.Summary != nil || c.Result != "no_consent" {
		t.Fatalf("stored after refusal: %v %+v", lines, c)
	}
}

func TestApprovalAndLimits(t *testing.T) {
	m, live, leg, s := start(t)
	planned(t, m, "b")
	if err := m.Approve("b"); err != ErrBusy {
		t.Errorf("concurrent call: %v", err)
	}
	s.Command(Command{Kind: "hangup"})
	<-s.finished
	_, _ = live, leg
	waitFor(t, "slot free", func() bool { return m.Active("a") == nil })
	if err := m.Approve("a"); err != ErrApproved {
		t.Errorf("redial without a new plan: %v", err)
	}
	_ = m.Store.Record(time.Now(), 1, 0)
	if err := m.Approve("b"); err != ErrDaily {
		t.Errorf("daily limit: %v", err)
	}
	_ = m.Store.Record(time.Now(), 0, 2)
	if err := m.Approve("b"); err != ErrBudget {
		t.Errorf("budget: %v", err)
	}
	if err := m.Store.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if dials, _, _ := m.Store.Usage(monthStart(time.Now())); dials != 2 {
		t.Errorf("deleting a call must not reset limits, dials=%d", dials)
	}
}

func TestSimulatedCall(t *testing.T) {
	m, live, _ := testManager(t)
	_ = m.Store.Save(&Call{ID: "s", CreatedAt: time.Now(), Mode: "sim", Task: "t", Language: "de", Status: "planned"})
	if err := m.Approve("s"); err != nil {
		t.Fatal(err)
	}
	s := m.Active("s")
	live.events <- LiveEvent{AgentText: "Guten Tag.", TurnComplete: true}
	waitFor(t, "greeting and generated reply", func() bool {
		live.mu.Lock()
		defer live.mu.Unlock()
		return len(live.texts) == 2
	})
	s.Command(Command{Kind: "hangup"})
	<-s.finished
}

func TestRetentionAndDeletion(t *testing.T) {
	m, _, _ := testManager(t)
	old := &Call{ID: "old", CreatedAt: time.Now().AddDate(0, 0, -100), Status: "done"}
	_ = m.Store.Save(old)
	_ = m.Store.AddLine("old", Line{At: time.Now(), Speaker: "agent", Text: "x"})
	planned(t, m, "new")
	if err := m.Store.Purge(time.Now().AddDate(0, 0, -m.Store.RetentionDays())); err != nil {
		t.Fatal(err)
	}
	calls, _ := m.Store.List()
	lines, _ := m.Store.Lines("old")
	if len(calls) != 1 || calls[0].ID != "new" || len(lines) != 0 {
		t.Fatalf("calls=%d lines=%d", len(calls), len(lines))
	}
}
