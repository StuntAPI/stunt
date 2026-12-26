package main

import (
	"bytes"
	"encoding/json"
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

func loopback(target string) error {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil || u.Port() == "" {
		return errors.New("use an HTTP loopback IP and explicit port")
	}
	return nil
}

// Replaying the same file preserves the delivery identifier and signed bytes.
// Explicit retries let tests interleave deliveries, crashes and snapshot changes.
func replay(path, target string) error {
	if err := loopback(target); err != nil {
		return err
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
	token := ""
	if play {
		token = filepath.Join(filepath.Dir(path), "push.jwt")
	}
	_, err = post(payload, target, token)
	return err
}

var localClient = http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func post(payload []byte, target, token string) (int, error) {
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	play := token != ""
	if play {
		data, err := os.ReadFile(token)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+string(data))
	}
	resp, err := localClient.Do(req)
	if err != nil {
		return 0, errors.New("local delivery failed")
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	if play {
		switch code {
		case 200, 201, 202, 204:
			return code, nil
		}
	} else if code >= 200 && code <= 206 {
		return code, nil
	}
	return code, fmt.Errorf("delivery not acknowledged (HTTP %d)", code)
}

type delivery struct {
	ID      string          `json:"id"`
	Payload json.RawMessage `json:"payload"`
}

func control(queue string, body []byte) (delivery, error) {
	var item delivery
	req, err := http.NewRequest(http.MethodPut, queue, bytes.NewReader(body))
	if err != nil {
		return item, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Stunt-Fixture", "1")
	resp, err := localClient.Do(req)
	if err != nil {
		return item, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 204:
		return item, nil
	case 200:
		if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
			return item, err
		}
		if item.ID == "" || len(item.Payload) == 0 {
			return item, errors.New("invalid delivery")
		}
		return item, nil
	default:
		return item, fmt.Errorf("delivery control returned HTTP %d", resp.StatusCode)
	}
}

// Pull outside the purchase lock so the receiver can query the store. A crash
// before reporting the result leaves the same message available for redelivery.
func drain(queue, target, token string) error {
	if err := loopback(queue); err != nil {
		return err
	}
	if err := loopback(target); err != nil {
		return err
	}
	for attempts := 0; ; {
		item, err := control(queue, []byte("{}"))
		if err != nil || item.ID == "" {
			return err
		}
		var envelope struct {
			Message json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal(item.Payload, &envelope); err != nil {
			return err
		}
		if (len(envelope.Message) > 0) != (token != "") {
			return errors.New("supply -push-token only for Play")
		}
		status, sendErr := post(item.Payload, target, token)
		report, err := json.Marshal(map[string]any{"id": item.ID, "status": status})
		if err != nil {
			return err
		}
		if _, err = control(queue, report); err != nil {
			return err
		}
		if sendErr == nil {
			attempts = 0
			continue
		}
		if token == "" || attempts >= 3 {
			return sendErr
		}
		time.Sleep(time.Second << attempts)
		attempts++
	}
}
