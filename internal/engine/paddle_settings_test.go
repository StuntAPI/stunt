package engine

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"stuntapi.com/stunt/internal/manifest"
	"testing"
)

func TestPaddleSettings(t *testing.T) {
	dir, err := filepath.Abs("../../adapters/paddle-style")
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(&manifest.Manifest{Path: filepath.Join(t.TempDir(), "stunt.yaml"), Version: 1, Network: manifest.Network{Mode: "port"}, Services: map[string]manifest.Service{"paddle": {Adapter: dir}}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	addrs, stop, err := e.ServeForTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	call := func(method, path, body string, want int, auth bool) any {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, addrs["paddle"]+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req.Header.Set("Authorization", "Bearer pdl_sdbx_apikey_stunt")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, resp.StatusCode, want, raw)
		}
		if want == 204 {
			return nil
		}
		var result struct {
			Data any
			Meta map[string]any
		}
		if err = json.Unmarshal(raw, &result); err != nil || result.Meta["request_id"] == nil {
			t.Fatalf("invalid response envelope %s", path)
		}
		return result.Data
	}
	get := func(path string) map[string]any { t.Helper(); return call("GET", path, "", 200, true).(map[string]any) }
	for _, path := range []string{"/", "/countries", "/currencies", "/ips"} {
		if call("GET", path, "", 200, false) == nil {
			t.Fatal("empty public resource", path)
		}
	}
	if get("/")["caller"].(map[string]any)["auth_type"] != "api_key" {
		t.Fatal("missing caller")
	}
	call("GET", "/account", "", 401, false)
	call("PATCH", "/account", `{"email":"invalid"}`, 400, true)
	call("PATCH", "/account", `{"email":"studio@example.test"}`, 200, true)
	if get("/account")["email"] != "studio@example.test" {
		t.Fatal("email not saved")
	}
	for _, tc := range []struct{ path, body, bad string }{
		{"balance-currency", `{"preferred":"GBP"}`, `{"preferred":"XYZ"}`},
		{"checkout-features", `{"audience_opt_in":"never"}`, `{"discounts_enabled":2}`},
		{"checkout-payment-methods", `{"payment_methods":{"apple_pay":{"enabled":true}}}`, `{"payment_methods":{"card":{"enabled":2}}}`},
		{"checkout-recovery", `{"enabled":true,"discount":{"type":"percentage","amount":"25"}}`, `{"discount":{"type":"percentage","amount":"101"}}`},
		{"checkout-styles-overlay", `{"primary_checkout_color":"#1cA0FF"}`, `{"primary_checkout_color":"invalid"}`},
		{"checkout-url", `{"default_url":"https://shop.test/checkout"}`, `{"default_url":"http://shop.test/checkout"}`},
		{"currency-conversions", `{"GBP":{"enabled":false}}`, `{"ABC":{"enabled":true}}`},
		{"statement-descriptor", `{"name":"DEMO 123"}`, `{"name":"invalid!"}`},
		{"tax", `{"default_tax_mode":"exclusive"}`, `{"default_tax_mode":"ignore"}`},
	} {
		path := "/settings/" + tc.path
		before, _ := json.Marshal(get(path))
		updated, _ := json.Marshal(call("PATCH", path, tc.body, 200, true))
		call("PATCH", path, tc.bad, 400, true)
		saved, _ := json.Marshal(get(path))
		if string(before) == string(saved) || string(updated) != string(saved) {
			t.Fatal("setting did not persist correctly", path)
		}
	}
	domain := call("GET", "/checkout-domains", "", 200, true).([]any)[0].(map[string]any)
	path := "/checkout-domains/" + domain["id"].(string)
	call("POST", path+"/verify-payment-method", `{"payment_method":"apple_pay"}`, 200, true)
	if get(path)["payment_method_verification"].(map[string]any)["apple_pay"].(map[string]any)["status"] != "verified" {
		t.Fatal("verification status")
	}
	call("DELETE", path, "", 204, true)
	call("GET", path, "", 404, true)
	list := call("GET", "/verifications", "", 200, true).([]any)
	if get("/verifications/" + list[0].(map[string]any)["id"].(string))["status"] != "completed" {
		t.Fatal("verification missing")
	}
	token := call("POST", "/client-tokens", `{"name":"Demo"}`, 201, true).(map[string]any)
	path = "/client-tokens/" + token["id"].(string)
	if get(path)["status"] != "active" {
		t.Fatal("not active")
	}
	call("PATCH", path, `{"status":"revoked"}`, 200, true)
	call("PATCH", path, `{"status":"active"}`, 400, true)
	if len(call("GET", "/client-tokens?status=revoked", "", 200, true).([]any)) != 1 {
		t.Fatal("revocation missing")
	}
}
