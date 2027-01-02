package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	sessionCookie = "__Host-session"
	flowCookie    = "__Host-flow"
)

// Auth signs in exactly one person, the owner, at PocketID.
type Auth struct {
	Issuer, ClientID, ClientSecret, RedirectURL, OwnerEmail string

	key []byte // sessions end when the process restarts

	mu       sync.Mutex
	provider *oidc.Provider
}

func NewAuth(issuer, id, secret, redirect, owner string) *Auth {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return &Auth{Issuer: issuer, ClientID: id, ClientSecret: secret, RedirectURL: redirect, OwnerEmail: owner, key: key}
}

// discover is lazy so the app starts even while PocketID is down.
func (a *Auth) discover(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.provider == nil {
		p, err := oidc.NewProvider(context.WithoutCancel(ctx), a.Issuer)
		if err != nil {
			return nil, nil, err
		}
		a.provider = p
	}
	return a.provider, &oauth2.Config{ClientID: a.ClientID, ClientSecret: a.ClientSecret, RedirectURL: a.RedirectURL,
		Endpoint: a.provider.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "email"}}, nil
}

func (a *Auth) sign(expires time.Time) string {
	v := strconv.FormatInt(expires.Unix(), 10)
	m := hmac.New(sha256.New, a.key)
	m.Write([]byte(v))
	return v + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *Auth) valid(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	v, _, _ := strings.Cut(c.Value, ".")
	unix, err := strconv.ParseInt(v, 10, 64)
	if err != nil || time.Now().Unix() > unix {
		return false
	}
	return hmac.Equal([]byte(a.sign(time.Unix(unix, 0))), []byte(c.Value))
}

func cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
}

func (a *Auth) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", func(w http.ResponseWriter, r *http.Request) {
		_, cfg, err := a.discover(r.Context())
		if err != nil {
			http.Error(w, "sign-in is unavailable", http.StatusBadGateway)
			return
		}
		state, verifier := rand.Text(), oauth2.GenerateVerifier()
		http.SetCookie(w, cookie(flowCookie, state+"."+verifier, 600))
		http.Redirect(w, r, cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), http.StatusFound)
	})
	mux.HandleFunc("GET /auth/callback", func(w http.ResponseWriter, r *http.Request) {
		flow, err := r.Cookie(flowCookie)
		if err != nil {
			http.Redirect(w, r, "/auth/login", http.StatusFound)
			return
		}
		state, verifier, _ := strings.Cut(flow.Value, ".")
		if state == "" || r.URL.Query().Get("state") != state {
			http.Error(w, "bad state", http.StatusBadRequest)
			return
		}
		p, cfg, err := a.discover(r.Context())
		if err != nil {
			http.Error(w, "sign-in is unavailable", http.StatusBadGateway)
			return
		}
		token, err := cfg.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(verifier))
		if err != nil {
			http.Error(w, "sign-in failed", http.StatusUnauthorized)
			return
		}
		raw, _ := token.Extra("id_token").(string)
		id, err := p.Verifier(&oidc.Config{ClientID: a.ClientID}).Verify(r.Context(), raw)
		if err != nil {
			http.Error(w, "sign-in failed", http.StatusUnauthorized)
			return
		}
		var claims struct {
			Email string `json:"email"`
		}
		if id.Claims(&claims) != nil || !strings.EqualFold(claims.Email, a.OwnerEmail) {
			http.Error(w, "this account has no access", http.StatusForbidden)
			return
		}
		http.SetCookie(w, cookie(flowCookie, "", -1))
		http.SetCookie(w, cookie(sessionCookie, a.sign(time.Now().Add(12*time.Hour)), 12*3600))
		http.Redirect(w, r, "/", http.StatusFound)
	})
}

// Protect lets only the signed-in owner through. Writes also need a header a
// cross-site form cannot set.
func (a *Auth) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.valid(r) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "sign in", http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/auth/login", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}
