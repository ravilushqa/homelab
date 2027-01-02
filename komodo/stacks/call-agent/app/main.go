// Command call-agent places phone calls on its owner's behalf with a
// speech-to-speech model, and keeps what was agreed.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil {
		return v
	}
	return def
}

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe the running server and exit")
	flag.Parse()
	addr := env("LISTEN", ":8080")
	if *healthcheck {
		_, port, _ := net.SplitHostPort(addr)
		resp, err := http.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || resp.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log, addr); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	require := func(keys ...string) error {
		for _, k := range keys {
			if os.Getenv(k) == "" {
				return errors.New(k + " is required")
			}
		}
		return nil
	}
	if err := require("GEMINI_API_KEY", "OWNER_NAME"); err != nil {
		return err
	}
	store, err := OpenStore(env("DB_PATH", "/data/call-agent.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	if err := interrupted(store); err != nil {
		return err
	}
	ai, err := NewGemini(ctx, os.Getenv("GEMINI_API_KEY"),
		env("LIVE_MODEL", "gemini-live-1"), env("TEXT_MODEL", "gemini-3.8-flash"), env("VOICE", "Kore"),
		Prices{TextIn: envFloat("PRICE_TEXT_IN", 0.75), TextOut: envFloat("PRICE_TEXT_OUT", 4.5),
			AudioIn: envFloat("PRICE_AUDIO_IN", 3), AudioOut: envFloat("PRICE_AUDIO_OUT", 12),
			PlanIn: envFloat("PRICE_PLAN_IN", 1.5), PlanOut: envFloat("PRICE_PLAN_OUT", 7.5)})
	if err != nil {
		return err
	}
	m := &Manager{Store: store, AI: ai, Sim: SimDialer{}, Owner: os.Getenv("OWNER_NAME"), Log: log,
		Limits: Limits{
			MaxCall:       time.Duration(envFloat("MAX_CALL_SECONDS", 600)) * time.Second,
			DailyCalls:    int(envFloat("DAILY_CALL_LIMIT", 10)),
			MonthlyBudget: envFloat("MONTHLY_BUDGET_USD", 10),
			OwnerReply:    60 * time.Second,
		}}
	server := &Server{M: m}

	if env("PHONE_ENABLED", "false") == "true" {
		if err := require("AMI_SECRET"); err != nil {
			return err
		}
		ast := &Asterisk{AMIAddr: env("AMI_ADDR", "asterisk:5038"), AMIUser: env("AMI_USER", "call-agent"),
			AMISecret: os.Getenv("AMI_SECRET"), AdvertiseAddr: env("AUDIOSOCKET_ADVERTISE", "call-agent:9092"), Endpoint: "telekom"}
		ln, err := net.Listen("tcp", env("AUDIOSOCKET_LISTEN", ":9092"))
		if err != nil {
			return err
		}
		defer ln.Close()
		go func() { _ = ast.Serve(ln) }()
		m.Phone, server.Reg = ast, ast.Registered
		go watchRegistration(ctx, log, ast.Registered, 30*time.Second)
	}

	if env("AUTH_DISABLED", "false") == "true" {
		host, _, _ := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return errors.New("AUTH_DISABLED is only allowed when LISTEN is a loopback address")
		}
	} else {
		if err := require("OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "OWNER_EMAIL", "PUBLIC_URL"); err != nil {
			return err
		}
		server.Auth = NewAuth(env("OIDC_ISSUER", "https://pocketid.ravil.space"), os.Getenv("OIDC_CLIENT_ID"),
			os.Getenv("OIDC_CLIENT_SECRET"), os.Getenv("PUBLIC_URL")+"/auth/callback", os.Getenv("OWNER_EMAIL"))
	}

	go func() {
		if err := CheckLive(ctx, ai); err != nil {
			log.Error("gemini live check failed", "err", err)
			return
		}
		log.Info("gemini live check passed")
	}()

	go func() {
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			if err := store.Purge(time.Now().AddDate(0, 0, -store.RetentionDays())); err != nil {
				log.Error("purge", "err", err)
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				return
			}
		}
	}()

	srv := &http.Server{Addr: addr, Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	log.Info("listening", "addr", addr, "phone", m.Phone != nil)
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	m.Shutdown(shutdown)
	_ = srv.Close() // event streams never finish on their own
	return nil
}

// interrupted closes calls a previous process left unfinished.
func interrupted(s *Store) error {
	calls, err := s.List()
	if err != nil {
		return err
	}
	for _, c := range calls {
		switch c.Status {
		case "planned", "done", "failed":
		default:
			c.Status, c.Result, c.Error = "failed", "failed", "interrupted by a restart"
			if err := s.Save(c); err != nil {
				return err
			}
		}
	}
	return nil
}

// watchRegistration logs every change of the trunk's state, without the number.
func watchRegistration(ctx context.Context, log *slog.Logger, registered func(context.Context) (bool, error), every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	last := ""
	for {
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
		state := "not registered"
		if ok, err := registered(ctx); err != nil {
			state = "asterisk unreachable"
		} else if ok {
			state = "registered"
		}
		if state != last {
			log.Info("telephone line", "state", state)
			last = state
		}
	}
}
