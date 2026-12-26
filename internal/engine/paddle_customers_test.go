package engine

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"stuntapi.com/stunt/internal/manifest"
)

func TestPaddleStyleCustomers(t *testing.T) {
	dir, err := filepath.Abs("../../adapters/paddle-style")
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(&manifest.Manifest{
		Path: filepath.Join(t.TempDir(), "stunt.yaml"), Version: 1,
		Network:  manifest.Network{Mode: "port"},
		Services: map[string]manifest.Service{"paddle": {Adapter: dir}},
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
	call := func(method, path string, body map[string]any, token string, want int) any {
		t.Helper()
		var payload []byte
		if body != nil {
			payload, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequest(method, base+path, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			Data  any            `json:"data"`
			Error map[string]any `json:"error"`
			Meta  map[string]any `json:"meta"`
		}
		if resp.StatusCode != http.StatusNoContent {
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatalf("%s %s decode: %v", method, path, err)
			}
		}
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d: %+v", method, path, resp.StatusCode, want, result)
		}
		if want >= 400 && result.Error["code"] == nil {
			t.Fatalf("%s %s missing API error: %+v", method, path, result)
		}
		return result.Data
	}

	// Auth and customer creation enforce required input and unique email state.
	call(http.MethodPost, "/customers", map[string]any{"email": "dev@example.test"}, "", http.StatusUnauthorized)
	call(http.MethodPost, "/customers", map[string]any{"email": "invalid"}, key, http.StatusBadRequest)
	customer := call(http.MethodPost, "/customers", map[string]any{"email": "dev@example.test", "name": "Dev Example", "custom_data": map[string]any{"account": "sample"}}, key, http.StatusCreated).(map[string]any)
	customerID, _ := customer["id"].(string)
	if !strings.HasPrefix(customerID, "ctm_") || len(customerID) != 30 || customer["status"] != "active" || customer["locale"] != "en" {
		t.Fatalf("unexpected created customer: %#v", customer)
	}
	call(http.MethodPost, "/customers", map[string]any{"email": "DEV@example.test"}, key, http.StatusConflict)
	archived := call(http.MethodPost, "/customers", map[string]any{"email": "archived@example.test"}, key, http.StatusCreated).(map[string]any)
	call(http.MethodPatch, "/customers/"+archived["id"].(string), map[string]any{"status": "archived"}, key, http.StatusOK)
	if got := call(http.MethodGet, "/customers", nil, key, http.StatusOK).([]any); len(got) != 1 || got[0].(map[string]any)["id"] != customer["id"] {
		t.Fatalf("default customer list should include active customers only: %#v", got)
	}
	if got := call(http.MethodGet, "/customers?status=archived", nil, key, http.StatusOK).([]any); len(got) != 1 || got[0].(map[string]any)["id"] != archived["id"] {
		t.Fatalf("archived customer filter: %#v", got)
	}
	if got := call(http.MethodGet, "/customers/"+customerID, nil, key, http.StatusOK).(map[string]any); got["email"] != customer["email"] {
		t.Fatalf("customer retrieve: %#v", got)
	}
	call(http.MethodPatch, "/customers/"+customerID, map[string]any{"email": "new@example.test", "locale": "en-GB"}, key, http.StatusOK)
	call(http.MethodPatch, "/customers/"+customerID, map[string]any{"id": "ctm_override"}, key, http.StatusBadRequest)

	// Nested address and business operations require an existing owning customer.
	address := call(http.MethodPost, "/customers/"+customerID+"/addresses", map[string]any{"country_code": "US", "first_line": "1 Test Way", "postal_code": "10001"}, key, http.StatusCreated).(map[string]any)
	addressID := address["id"].(string)
	if address["customer_id"] != customerID || address["status"] != "active" {
		t.Fatalf("address ownership: %#v", address)
	}
	call(http.MethodPatch, "/customers/"+customerID+"/addresses/"+addressID, map[string]any{"city": "New York"}, key, http.StatusOK)
	call(http.MethodGet, "/customers/ctm_00000000000000000000000000/addresses/"+addressID, nil, key, http.StatusNotFound)

	business := call(http.MethodPost, "/customers/"+customerID+"/businesses", map[string]any{"name": "Sample LLC", "contacts": []any{map[string]any{"name": "Dev Example", "email": "billing@example.test"}}}, key, http.StatusCreated).(map[string]any)
	businessID := business["id"].(string)
	if business["customer_id"] != customerID || business["name"] != "Sample LLC" {
		t.Fatalf("business ownership: %#v", business)
	}
	call(http.MethodPatch, "/customers/"+customerID+"/businesses/"+businessID, map[string]any{"tax_identifier": "SYNTHETIC-01"}, key, http.StatusOK)
	call(http.MethodPost, "/customers/"+customerID+"/businesses", map[string]any{}, key, http.StatusBadRequest)

	// Auth-token minting and portal sessions return the documented response shapes.
	token := call(http.MethodPost, "/customers/"+customerID+"/auth-token", nil, key, http.StatusOK).(map[string]any)
	if token["customer_auth_token"] == nil || token["expires_at"] == nil {
		t.Fatalf("customer auth token: %#v", token)
	}
	subscriptionID := "sub_00000000000000000000000001"
	portal := call(http.MethodPost, "/customers/"+customerID+"/portal-sessions", map[string]any{"subscription_ids": []any{subscriptionID}}, key, http.StatusCreated).(map[string]any)
	urls := portal["urls"].(map[string]any)
	if portal["customer_id"] != customerID || urls["general"] == nil || len(urls["subscriptions"].([]any)) != 1 {
		t.Fatalf("portal session: %#v", portal)
	}
	call(http.MethodPost, "/customers/"+customerID+"/portal-sessions", map[string]any{"subscription_ids": []any{subscriptionID, subscriptionID}}, key, http.StatusBadRequest)

	// Lists are scoped to the path customer, and the read-only methods do not
	// invent payment methods or credit balances for a new customer.
	for path, want := range map[string]int{"/addresses": 1, "/businesses": 1, "/credit-balances": 0, "/payment-methods": 0} {
		list, ok := call(http.MethodGet, "/customers/"+customerID+path, nil, key, http.StatusOK).([]any)
		if !ok || len(list) != want {
			t.Fatalf("GET %s returned %#v, want %d records", path, list, want)
		}
		for _, row := range list {
			if row.(map[string]any)["customer_id"] != customerID {
				t.Fatalf("unscoped record in %s: %#v", path, row)
			}
		}
	}
	call(http.MethodGet, "/customers/"+customerID+"/payment-methods/paym_missing", nil, key, http.StatusNotFound)
	call(http.MethodDelete, "/customers/"+customerID+"/payment-methods/paym_missing", nil, key, http.StatusNotFound)

	type obj = map[string]any
	customerPath := "/customers/" + customerID
	for path, field := range map[string]string{"/addresses/" + addressID: "city", "/businesses/" + businessID: "tax_identifier"} {
		if call("GET", customerPath+path, nil, key, 200).(obj)[field] == nil {
			t.Fatal("missing updated field", field)
		}
	}
	txn := call("POST", "/transactions", obj{"customer_id": customerID, "address_id": addressID,
		"checkout": obj{"url": "https://shop.test/checkout"},
		"items":    []any{obj{"quantity": 1, "price": obj{"description": "Book", "tax_mode": "internal", "product": obj{"name": "Book", "tax_category": "standard"}, "unit_price": obj{"amount": "650", "currency_code": "USD"}}}}}, key, 201).(obj)
	complete := "/_stunt/transactions/" + txn["id"].(string) + "/complete"
	for range 2 {
		call("POST", complete, obj{"save_payment_method": true}, key, 200)
	}
	methods := call("GET", customerPath+"/payment-methods", nil, key, 200).([]any)
	if len(methods) != 1 {
		t.Fatalf("got %d saved methods after retry", len(methods))
	}
	path := "/payment-methods/" + methods[0].(obj)["id"].(string)
	call("GET", "/customers/"+archived["id"].(string)+path, nil, key, 404)
	if call("GET", customerPath+path, nil, key, 200).(obj)["address_id"] != addressID {
		t.Fatal("wrong billing address")
	}
	call("DELETE", customerPath+path, nil, key, 204)
	call("GET", customerPath+path, nil, key, 404)
}
