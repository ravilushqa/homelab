package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

//go:embed web
var webFiles embed.FS

type Server struct {
	M    *Manager
	Reg  func(context.Context) (bool, error) // trunk registration, nil without a phone line
	Auth *Auth                               // nil only for local development
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrBusy), errors.Is(err, ErrApproved):
		status = http.StatusConflict
	case errors.Is(err, ErrBudget), errors.Is(err, ErrDaily):
		status = http.StatusTooManyRequests
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func (s *Server) Handler() http.Handler {
	app := http.NewServeMux()
	web, _ := fs.Sub(webFiles, "web")
	app.Handle("GET /", http.FileServerFS(web))
	app.HandleFunc("GET /api/status", s.status)
	app.HandleFunc("POST /api/calls", s.plan)
	app.HandleFunc("GET /api/calls", s.list)
	app.HandleFunc("GET /api/calls/{id}", s.get)
	app.HandleFunc("DELETE /api/calls/{id}", s.remove)
	app.HandleFunc("POST /api/calls/{id}/approve", s.approve)
	app.HandleFunc("POST /api/calls/{id}/{command}", s.command)
	app.HandleFunc("GET /api/calls/{id}/events", s.events)
	app.HandleFunc("GET /api/calls/{id}/audio", s.audio)
	app.HandleFunc("GET /api/contacts", s.contacts)
	app.HandleFunc("POST /api/contacts", s.addContact)
	app.HandleFunc("DELETE /api/contacts/{id}", s.deleteContact)
	app.HandleFunc("PUT /api/settings", s.settings)

	csrf := http.NewCrossOriginProtection()
	var protected http.Handler = csrf.Handler(app)
	root := http.NewServeMux()
	if s.Auth != nil {
		s.Auth.Routes(root)
		protected = s.Auth.Protect(protected)
	}
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		if _, _, err := s.M.Store.Usage(time.Now()); err != nil {
			http.Error(w, "storage", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	root.Handle("/", protected)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; frame-ancestors 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		root.ServeHTTP(w, r)
	})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	_, month, err := s.M.Store.Usage(monthStart(now))
	if err != nil {
		fail(w, err)
		return
	}
	out := map[string]any{
		"phone": s.M.Phone != nil, "registered": false,
		"month_cost_usd": month, "budget_usd": s.M.Limits.MonthlyBudget,
		"max_call_seconds": int(s.M.Limits.MaxCall.Seconds()), "retention_days": s.M.Store.RetentionDays(),
	}
	if s.Reg != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		registered, err := s.Reg(ctx)
		out["registered"] = registered
		if err != nil {
			out["phone_error"] = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type planRequest struct {
	Mode         string `json:"mode"`
	Number       string `json:"number"`
	Contact      string `json:"contact"`
	Task         string `json:"task"`
	Language     string `json:"language"`
	Instructions string `json:"instructions"`
}

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	var p planRequest
	if err := readJSON(w, r, &p); err != nil {
		fail(w, err)
		return
	}
	if p.Language == "" {
		p.Language = "de"
	}
	switch {
	case p.Mode != "phone" && p.Mode != "sim" && p.Mode != "sim_manual":
		fail(w, errors.New("unknown mode"))
		return
	case languages[p.Language] == "":
		fail(w, errors.New("unknown language"))
		return
	case strings.TrimSpace(p.Task) == "" || len(p.Task) > 4000 || len(p.Instructions) > 4000 || len(p.Contact) > 200:
		fail(w, errors.New("describe the task (up to 4000 characters)"))
		return
	}
	if p.Mode == "phone" {
		n, err := NormalizeNumber(p.Number)
		if err != nil {
			fail(w, err)
			return
		}
		p.Number = n
	} else {
		p.Number = ""
	}
	if err := s.M.CheckBudget(); err != nil {
		fail(w, err)
		return
	}
	_, id := newUUID()
	c := &Call{ID: id, CreatedAt: time.Now().UTC(), Mode: p.Mode, Number: p.Number, Contact: p.Contact,
		Task: p.Task, Language: p.Language, Instructions: p.Instructions, Status: "planned"}
	plan, cost, err := s.M.AI.Plan(r.Context(), c)
	_ = s.M.Store.Record(time.Now(), 0, cost)
	if err != nil {
		fail(w, err)
		return
	}
	c.Plan, c.CostUSD = plan, cost
	if err := s.M.Store.Save(c); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) list(w http.ResponseWriter, _ *http.Request) {
	calls, err := s.M.Store.List()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calls)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	c, err := s.M.Store.Get(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	lines, err := s.M.Store.Lines(c.ID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"call": c, "lines": lines, "active": s.M.Active(c.ID) != nil})
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.M.Active(id) != nil {
		fail(w, ErrBusy)
		return
	}
	if err := s.M.Store.Delete(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	if err := s.M.Approve(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) command(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("command")
	if kind != "hangup" && kind != "answer" && kind != "takeover" && kind != "say" {
		fail(w, ErrNotFound)
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if kind == "answer" || kind == "say" {
		if err := readJSON(w, r, &body); err != nil {
			fail(w, err)
			return
		}
	}
	sess := s.M.Active(r.PathValue("id"))
	if sess == nil || !sess.Command(Command{Kind: kind, Text: body.Text}) {
		fail(w, ErrNotFound)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	sess := s.M.Active(r.PathValue("id"))
	if sess == nil {
		w.WriteHeader(http.StatusNoContent) // tells EventSource to stop reconnecting
		return
	}
	snapshot, ch, cancel := sess.Subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	send := func(u Update) bool {
		data, _ := json.Marshal(u)
		_, err := fmt.Fprintf(w, "data: %s\n\n", data)
		return err == nil && rc.Flush() == nil
	}
	for _, u := range snapshot {
		if !send(u) {
			return
		}
	}
	for {
		select {
		case u := <-ch:
			if !send(u) {
				return
			}
		case <-sess.finished:
			for len(ch) > 0 {
				send(<-ch)
			}
			send(Update{Type: "end"})
			return
		case <-r.Context().Done():
			return
		}
	}
}

// audio carries a takeover: 8 kHz PCM16 in both directions.
func (s *Server) audio(w http.ResponseWriter, r *http.Request) {
	sess := s.M.Active(r.PathValue("id"))
	if sess == nil {
		fail(w, ErrNotFound)
		return
	}
	conn, err := websocket.Accept(w, r, nil) // rejects foreign origins
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	incoming, stop := sess.Listen()
	defer stop()
	go func() {
		defer cancel()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			select {
			case sess.OwnerAudio <- data:
			case <-sess.Done():
				return
			}
		}
	}()
	for {
		select {
		case pcm := <-incoming:
			if conn.Write(ctx, websocket.MessageBinary, pcm) != nil {
				return
			}
		case <-sess.Done():
			return
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) contacts(w http.ResponseWriter, _ *http.Request) {
	c, err := s.M.Store.Contacts()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) addContact(w http.ResponseWriter, r *http.Request) {
	var c struct {
		Name   string `json:"name"`
		Number string `json:"number"`
	}
	if err := readJSON(w, r, &c); err != nil {
		fail(w, err)
		return
	}
	n, err := NormalizeNumber(c.Number)
	if err != nil || strings.TrimSpace(c.Name) == "" {
		fail(w, errors.Join(errors.New("a name and a German number are required"), err))
		return
	}
	if err := s.M.Store.AddContact(strings.TrimSpace(c.Name), n); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) deleteContact(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		err = s.M.Store.DeleteContact(id)
	}
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	var v struct {
		RetentionDays int `json:"retention_days"`
	}
	if err := readJSON(w, r, &v); err != nil || v.RetentionDays < 1 || v.RetentionDays > 3650 {
		fail(w, errors.New("retention must be 1 to 3650 days"))
		return
	}
	if err := s.M.Store.SetRetentionDays(v.RetentionDays); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
