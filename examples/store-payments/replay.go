package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Replaying the same file preserves the delivery identifier and signed bytes.
// Explicit retries let tests interleave deliveries, crashes and snapshot changes.
func replay(path, target string) error {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil || u.Port() == "" {
		return errors.New("use an HTTP loopback IP and explicit port")
	}
	name := filepath.Base(path)
	play := strings.HasPrefix(name, "play-")
	if (!play && !strings.HasPrefix(name, "apple-")) || !strings.HasSuffix(name, "-push.json") {
		return errors.New("expected a generated *-push.json file")
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if play {
		token, err := os.ReadFile(filepath.Join(filepath.Dir(path), "push.jwt"))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+string(token))
	}
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("local delivery failed")
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	if play {
		switch code {
		case 200, 201, 202, 204:
			return nil
		}
	} else if code >= 200 && code <= 206 {
		return nil
	}
	return fmt.Errorf("delivery not acknowledged (HTTP %d)", code)
}
