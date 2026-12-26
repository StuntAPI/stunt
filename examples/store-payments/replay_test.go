package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"stuntapi.com/stunt/examples/store-payments/fixtures"
)

func TestReplayDuplicateAfterFailure(t *testing.T) {
	dir := t.TempDir()
	if err := fixtures.Generate(dir, "00000000-0000-4000-8000-000000000001", time.Now()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "play-partial-push.json")
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		want, readErr := os.ReadFile(path)
		token, tokenErr := os.ReadFile(filepath.Join(dir, "push.jwt"))
		if err != nil || readErr != nil || tokenErr != nil || !bytes.Equal(raw, want) || r.Header.Get("Authorization") != "Bearer "+string(token) {
			t.Error("changed delivery or missing bearer")
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	if err := replay(path, server.URL); err == nil {
		t.Fatal("unacknowledged message treated as delivered")
	}
	if err := replay(path, server.URL); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatal("unexpected automatic retry")
	}
}
