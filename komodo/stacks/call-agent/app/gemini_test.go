package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLiveUsesBetaEndpoint(t *testing.T) {
	path := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path <- r.URL.Path
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "ws"+strings.TrimPrefix(srv.URL, "http"))

	ai, err := NewGemini(t.Context(), "test-key", "gemini-live-1", "text", "Kore", Prices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckLive(t.Context(), ai); err == nil {
		t.Fatal("want the handshake error")
	}
	want := "/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	if got := <-path; got != want {
		t.Fatalf("path = %s, want %s", got, want)
	}
}
