package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAccess(t *testing.T) {
	m, _, _ := testManager(t)
	auth := NewAuth("https://issuer.invalid", "id", "secret", "https://x/auth/callback", "me@example.org")
	h := (&Server{M: m, Auth: auth}).Handler()
	do := func(method, path, body string, edit func(*http.Request)) int {
		r := httptest.NewRequest(method, "https://calls.example.org"+path, strings.NewReader(body))
		if edit != nil {
			edit(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	signed := func(value string) func(*http.Request) {
		return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookie, Value: value}) }
	}
	for _, path := range []string{"/api/calls", "/api/contacts", "/api/calls/x/events", "/api/calls/x/audio"} {
		if code := do("GET", path, "", nil); code != http.StatusUnauthorized {
			t.Errorf("%s without session: %d", path, code)
		}
	}
	if code := do("GET", "/", "", nil); code != http.StatusFound {
		t.Errorf("page without session: %d", code)
	}
	if code := do("GET", "/healthz", "", nil); code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
	good := auth.sign(time.Now().Add(time.Hour))
	if code := do("GET", "/api/calls", "", signed(good)); code != http.StatusOK {
		t.Errorf("signed in: %d", code)
	}
	for _, bad := range []string{good + "x", auth.sign(time.Now().Add(-time.Hour)), "9999999999.forged"} {
		if code := do("GET", "/api/calls", "", signed(bad)); code != http.StatusUnauthorized {
			t.Errorf("bad cookie %q: %d", bad, code)
		}
	}
	code := do("POST", "/api/calls", `{}`, func(r *http.Request) {
		signed(good)(r)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	})
	if code != http.StatusForbidden {
		t.Errorf("cross-site write: %d", code)
	}
	if code := do("POST", "/api/calls", `{"mode":"phone","number":"112","task":"t"}`, signed(good)); code != http.StatusBadRequest {
		t.Errorf("emergency number planned: %d", code)
	}
	if code := do("POST", "/api/calls", `{"mode":"phone","number":"030 1234567","task":"t"}`, signed(good)); code != http.StatusCreated {
		t.Errorf("plan: %d", code)
	}
}
