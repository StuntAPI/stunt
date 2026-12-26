package engine

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stuntapi.com/stunt/internal/manifest"
)

func paddleEventClient(t *testing.T) (*captureSink, func(string, string, string, int) any) {
	t.Helper()
	dir, err := filepath.Abs("../../adapters/paddle-style")
	if err != nil {
		t.Fatal(err)
	}
	sink := newCaptureSink()
	t.Cleanup(sink.close)
	e, err := New(&manifest.Manifest{Path: filepath.Join(t.TempDir(), "stunt.yaml"), Version: 1,
		Network: manifest.Network{Mode: "port"}, Services: map[string]manifest.Service{"paddle": {Adapter: dir, Config: map[string]any{"webhook_url": sink.srv.URL}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	addrs, stop, err := e.ServeForTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	call := func(method, path, body string, want int) any {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, addrs["paddle"]+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer pdl_sdbx_apikey_stunt")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			Data  any
			Error struct{ Code, Detail string }
		}
		if resp.StatusCode != 204 {
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatalf("%s %s: %d %v", method, path, resp.StatusCode, err)
			}
		}
		if resp.StatusCode != want || want >= 400 && result.Error.Code == "" {
			t.Fatalf("%s %s: %d want %d, error %+v", method, path, resp.StatusCode, want, result.Error)
		}
		return result.Data
	}
	return sink, call
}

func TestPaddleEvents(t *testing.T) {
	sink, call := paddleEventClient(t)
	type obj = map[string]any
	get := func(path string) any { t.Helper(); return call("GET", path, "", 200) }
	if n := len(get("/event-types").([]any)); n != 56 {
		t.Fatalf("event types: %d", n)
	}
	if n := len(get("/simulation-types").([]any)); n != 61 {
		t.Fatalf("simulation types: %d", n)
	}
	destination := func(source string) string {
		t.Helper()
		body := fmt.Sprintf(`{"description":"Checkout","type":"url","destination":"https://example.test/notify","traffic_source":%q,"subscribed_events":["customer.created"]}`, source)
		setting := call("POST", "/notification-settings", body, 201).(obj)
		if setting["subscribed_events"].([]any)[0].(obj)["name"] != "customer.created" {
			t.Fatal("missing event metadata")
		}
		return setting["id"].(string)
	}
	sid := destination("all")
	simBody := fmt.Sprintf(`{"name":"Demo","type":"customer.created","notification_setting_id":%q,"payload":{"name":"Sample"}}`, sid)
	sim := call("POST", "/simulations", simBody, 201).(obj)
	path := "/simulations/" + sim["id"].(string)
	run := call("POST", path+"/runs", "", 201).(obj)
	runPath := path + "/runs/" + run["id"].(string)
	data := get(runPath + "?include=events").(obj)
	event := data["events"].([]any)[0].(obj)
	if data["status"] != "completed" || event["payload"].(obj)["name"] != "Sample" {
		t.Fatalf("run: %v", data)
	}
	raw, header := sink.awaitDelivery(t, time.Second)
	secret := get("/notification-settings/" + sid).(obj)["endpoint_secret_key"].(string)
	stamp, sum, ok := strings.Cut(strings.TrimPrefix(header.Get("Paddle-Signature"), "ts="), ";h1=")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + ":"))
	mac.Write(raw)
	if !ok || sum != hex.EncodeToString(mac.Sum(nil)) || string(raw) != event["request"].(obj)["body"] {
		t.Fatal("simulation request must match signed delivery")
	}
	eventPath := runPath + "/events/" + event["id"].(string)
	if get(eventPath).(obj)["event_type"] != "customer.created" {
		t.Fatal("missing event")
	}
	replay := call("POST", eventPath+"/replay", "", 202).(obj)
	if replay["id"] == event["id"] || len(get(runPath+"/events").([]any)) != 2 {
		t.Fatal("simulation replay must append a new event")
	}
	if len(get(path+"/runs").([]any)) != 1 || get(path).(obj)["last_run_at"] == nil || len(get("/simulations?notification_setting_id="+sid).([]any)) != 1 {
		t.Fatal("missing simulation history")
	}
	if len(get("/events").([]any)) != 0 || len(get("/notifications").([]any)) != 0 {
		t.Fatal("simulation polluted platform history")
	}
	platform := destination("platform")
	call("POST", "/simulations", strings.Replace(simBody, sid, platform, 1), 400)
	scenario := fmt.Sprintf(`{"name":"Dunning","notification_setting_id":%q,"type":"subscription_renewal","config":{"subscription_renewal":{"options":{"payment_outcome":"failed","dunning_exhausted_action":"subscription_paused"}}}}`, sid)
	second := call("POST", "/simulations", scenario, 201).(obj)
	secondPath := "/simulations/" + second["id"].(string)
	call("GET", strings.Replace(eventPath, path, secondPath, 1), "", 404)
	call("POST", secondPath+"/runs", "", 201)
	history := get(secondPath + "/runs?include=events").([]any)[0].(obj)["events"].([]any)
	if history[len(history)-1].(obj)["event_type"] != "subscription.paused" {
		t.Fatalf("expected dunning pause, got %v", history[len(history)-1])
	}
	call("PATCH", secondPath, `{"status":"archived"}`, 200)
	call("POST", secondPath+"/runs", "", 400)
	call("PATCH", "/notification-settings/"+platform, `{"active":false}`, 200)
	if len(get("/notification-settings?active=false").([]any)) != 1 {
		t.Fatal("expected one disabled setting")
	}
	call("PATCH", "/notification-settings/"+sid, `{"subscribed_events":["not.real"]}`, 400)
	call("POST", "/customers", `{"email":"events@example.test"}`, 201)
	events := get("/events?event_type=customer.created&filter=events").([]any)
	if len(events) != 1 || events[0].(obj)["id"] != nil {
		t.Fatalf("event history: %v", events)
	}
	call("GET", "/events?from=invalid", "", 400)
	if len(get("/events?from=2019-01-01T00:00:00Z&to=2019-12-01T00:00:00Z").([]any)) != 0 {
		t.Fatal("date filter returned a current event")
	}
	notifications := get("/notifications").([]any)
	if len(notifications) != 1 || notifications[0].(obj)["notification_setting_id"] != sid {
		t.Fatalf("delivery routing: %v", notifications)
	}
	eventID := events[0].(obj)["event_id"]
	notificationPath := "/notifications/" + notifications[0].(obj)["id"].(string)
	logs := get(notificationPath + "/logs").([]any)
	if len(logs) != 1 || logs[0].(obj)["notification_id"] != nil || logs[0].(obj)["response_code"] != float64(200) {
		t.Fatalf("logs: %v", logs)
	}
	rest := call("POST", notificationPath+"/replay", "", 202).(obj)
	copyPath := "/notifications/" + rest["notification_id"].(string)
	copyRow := get(copyPath).(obj)
	if copyPath == notificationPath || copyRow["origin"] != "replay" || copyRow["payload"].(obj)["event_id"] != eventID || get(notificationPath).(obj)["replayed_at"] == nil {
		t.Fatalf("notification replay: %v", copyRow)
	}
	call("POST", copyPath+"/replay", "", 400)
	call("DELETE", "/notification-settings/"+sid, "", 204)
	call("GET", "/notification-settings/"+sid, "", 404)
	call("GET", notificationPath+"/logs", "", 404)
	call("POST", path+"/runs", "", 400)
}

func TestPaddleSignedEventCatalog(t *testing.T) {
	sink, call := paddleEventClient(t)
	type obj = map[string]any
	events := call("GET", "/event-types", "", 200).([]any)
	if len(events) != 56 {
		t.Fatalf("got %d event types", len(events))
	}
	setting := call("POST", "/notification-settings", `{"description":"Webhook checks","type":"url","destination":"https://example.test/notify","traffic_source":"all","subscribed_events":["customer.created"]}`, 201).(obj)
	secret := call("GET", "/notification-settings/"+setting["id"].(string), "", 200).(obj)["endpoint_secret_key"].(string)
	for _, item := range events {
		kind := item.(obj)["name"].(string)
		t.Run(kind, func(t *testing.T) {
			body := fmt.Sprintf(`{"name":"Delivery","type":%q,"notification_setting_id":%q}`, kind, setting["id"])
			sim := call("POST", "/simulations", body, 201).(obj)
			call("POST", "/simulations/"+sim["id"].(string)+"/runs", "", 201)
			raw, h := sink.awaitDelivery(t, time.Second)
			var msg struct {
				Type string `json:"event_type"`
				Data obj    `json:"data"`
			}
			if err := json.Unmarshal(raw, &msg); err != nil || msg.Type != kind || len(msg.Data) == 0 {
				t.Fatalf("invalid delivered %s envelope", kind)
			}
			stamp, sum, ok := strings.Cut(strings.TrimPrefix(h.Get("Paddle-Signature"), "ts="), ";h1=")
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write([]byte(stamp + ":"))
			mac.Write(raw)
			if !ok || sum != hex.EncodeToString(mac.Sum(nil)) {
				t.Fatalf("invalid %s signature", kind)
			}
		})
	}
}
