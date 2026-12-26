package engine

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"stuntapi.com/stunt/internal/manifest"
)

func TestPaddleStyleAdapter(t *testing.T) {
	sink := newCaptureSink()
	defer sink.close()
	dir, err := filepath.Abs("../../adapters/paddle-style")
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(&manifest.Manifest{
		Path: filepath.Join(t.TempDir(), "stunt.yaml"), Version: 1,
		Network:  manifest.Network{Mode: "port"},
		Services: map[string]manifest.Service{"paddle": {Adapter: dir, Config: map[string]any{"webhook_url": sink.srv.URL}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	addrs, stop, err := e.ServeForTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	base := addrs["paddle"]
	const key = "pdl_sdbx_apikey_stunt"
	const checkout = "https://shop.test/checkout"
	post := func(path string, body map[string]any, want int) map[string]any {
		t.Helper()
		raw, status := postJSONAuth(t, base+path, key, body)
		if status != want {
			t.Fatalf("POST %s = %d, want %d: %s", path, status, want, raw)
		}
		var resp struct{ Data, Error map[string]any }
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if want >= 400 && resp.Error["code"] == nil {
			t.Fatalf("missing error code: %s", raw)
		}
		return resp.Data
	}
	// ===== require sandbox authentication and valid inline prices =====
	for _, token := range []string{"", "pdl_live_apikey_stunt"} {
		if _, status := postJSONAuth(t, base+"/transactions", token, nil); status != 401 {
			t.Fatalf("invalid token: %d", status)
		}
	}
	unit := map[string]any{"amount": "-1", "currency_code": "USD"}
	price := map[string]any{"unit_price": unit, "description": "Book", "tax_mode": "internal", "product": map[string]string{"name": "Book", "tax_category": "standard"}}
	item := map[string]any{"price": price, "quantity": 2}
	request := map[string]any{"items": []any{item}, "checkout": map[string]string{"url": checkout}, "custom_data": map[string]string{"order": "A"}}
	post("/transactions", request, 400)
	unit["amount"] = "650"
	item["quantity"] = 1.5
	post("/transactions", request, 400)
	item["quantity"] = 2

	// ===== create and complete a draft checkout once =====
	draft := post("/transactions", request, 201)
	id, _ := draft["id"].(string)
	if !strings.HasPrefix(id, "txn_") || draft["status"] != "draft" || draft["checkout"].(map[string]any)["url"] != checkout+"?_ptxn="+id {
		t.Fatalf("draft: %v", draft)
	}
	refund := map[string]any{"action": "refund", "type": "full", "transaction_id": id, "reason": "Customer request"}
	post("/adjustments", refund, 400)
	complete := "/_stunt/transactions/" + id + "/complete"
	if _, status := postJSONAuth(t, base+complete, "", nil); status != 401 {
		t.Fatalf("unauthorized completion: %d", status)
	}
	for range 2 {
		paid := post(complete, nil, 200)
		if paid["status"] != "completed" || paid["id"] != id || paid["custom_data"].(map[string]any)["order"] != "A" || paid["details"].(map[string]any)["totals"].(map[string]any)["grand_total"] != "1300" {
			t.Fatalf("paid: %v", paid)
		}
	}
	// ===== refund a completed transaction once =====
	adjustment := post("/adjustments", refund, 201)
	if adjustment["status"] != "pending_approval" || adjustment["transaction_id"] != id || adjustment["totals"].(map[string]any)["total"] != "1300" {
		t.Fatalf("refund: %v", adjustment)
	}
	post("/adjustments", refund, 400)
	for path, want := range map[string]string{"/transactions/" + id: "completed", "/adjustments/" + adjustment["id"].(string): "approved"} {
		raw, status := getAuth(t, base+path, key)
		var result struct{ Data struct{ Status string } }
		if status != 200 || json.Unmarshal([]byte(raw), &result) != nil || result.Data.Status != want {
			t.Fatalf("GET %s: %d %s", path, status, raw)
		}
	}
	// ===== verify raw webhook signatures and status changes =====
	sink.mu.Lock()
	defer sink.mu.Unlock()
	want := map[string]string{"transaction.created": "draft", "transaction.completed": "completed", "adjustment.created": "pending_approval", "adjustment.updated": "approved"}
	for _, n := range sink.notifies {
		sig := n.hdr.Get("Paddle-Signature")
		stamp, sum, ok := strings.Cut(strings.TrimPrefix(sig, "ts="), ";h1=")
		ts, err := strconv.ParseInt(stamp, 10, 64)
		if !ok || !strings.HasPrefix(sig, "ts=") || err != nil || ts <= 0 {
			t.Fatalf("invalid signature %q", sig)
		}
		mac := hmac.New(sha256.New, []byte("pdl_ntfset_stunt_mock_0123456789abcdef0123456789abcdef"))
		mac.Write([]byte(stamp + ":"))
		mac.Write(n.body)
		if hex.EncodeToString(mac.Sum(nil)) != sum {
			t.Fatalf("signature mismatch for %s", n.body)
		}
		var event struct {
			ID       string    `json:"event_id"`
			Type     string    `json:"event_type"`
			Occurred time.Time `json:"occurred_at"`
			Data     struct{ Status, ID string }
		}
		if err := json.Unmarshal(n.body, &event); err != nil {
			t.Fatal(err)
		}
		state, found := want[event.Type]
		wantID := id
		if strings.HasPrefix(event.Type, "adjustment.") {
			wantID = adjustment["id"].(string)
		}
		if !found || event.Data.ID != wantID || event.Data.Status != state || event.Occurred.IsZero() || !strings.HasPrefix(event.ID, "evt_") {
			t.Fatalf("unexpected event: %s", n.body)
		}
		delete(want, event.Type)
	}
	if len(want) != 0 {
		t.Fatalf("missing events: %v", want)
	}
}
