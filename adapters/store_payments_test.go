package adapters_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stuntapi.com/stunt/examples/store-payments/fixtures"
	"stuntapi.com/stunt/internal/engine"
	"stuntapi.com/stunt/internal/manifest"
)

type object = map[string]any

const app = "test.example.store"

type stores struct {
	t      *testing.T
	dir    string
	base   map[string]string
	stop   func()
	server *engine.Engine
}

func start(t *testing.T) *stores {
	t.Helper()
	s := &stores{t: t, dir: t.TempDir()}
	if err := fixtures.Generate(s.dir, "00000000-0000-4000-8000-000000000001", time.Now()); err != nil {
		t.Fatal(err)
	}
	s.boot()
	t.Cleanup(func() { s.stop() })
	return s
}

func (s *stores) boot() {
	services := map[string]manifest.Service{}
	for name, adapter := range map[string]string{"apple": "apple-appstore-server-style", "play": "google-play-publisher-style"} {
		dir, err := filepath.Abs(adapter)
		if err != nil {
			s.t.Fatal(err)
		}
		services[name] = manifest.Service{Adapter: dir}
	}
	e, err := engine.New(&manifest.Manifest{Path: filepath.Join(s.dir, "stunt.yaml"), Version: 1, Network: manifest.Network{Mode: "port"}, Services: services})
	if err != nil {
		s.t.Fatal(err)
	}
	addrs, cancel, err := e.ServeForTest(s.t.Context())
	if err != nil {
		_ = e.Close()
		s.t.Fatal(err)
	}
	s.base = addrs
	s.server = e
	s.stop = func() {
		cancel()
		if err := e.Close(); err != nil {
			s.t.Error(err)
		}
	}
}

func (s *stores) file(name string) string {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

func (s *stores) call(method, endpoint, token, body string, want int) object {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.t.Context(), method, endpoint, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == "PUT" && strings.HasPrefix(req.URL.Path, "/_stunt/") {
		req.Header.Set("X-Stunt-Fixture", "1")
	}
	req.Header.Set("Content-Type", "application/json")
	if req.URL.Path == "/token" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if resp.StatusCode != want {
		s.t.Fatalf("%s %s: got %d, want %d", method, req.URL.Path, resp.StatusCode, want)
	}
	var result object
	if len(data) > 0 {
		if err = json.Unmarshal(data, &result); err != nil {
			s.t.Fatal(err)
		}
	}
	return result
}

func (s *stores) seed(name string) {
	endpoint := s.base["play"] + "/_stunt/" + app
	if strings.HasPrefix(name, "apple-") {
		endpoint = s.base["apple"] + "/_stunt/store"
	}
	s.call("PUT", endpoint, "", s.file(name+".json"), 200)
}
