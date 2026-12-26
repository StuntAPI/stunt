package engine

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"stuntapi.com/stunt/internal/manifest"
)

func TestPaddleCatalogAPI(t *testing.T) {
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
	const key = "pdl_sdbx_apikey_catalog_test"
	call := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		var payload io.Reader
		if body != nil {
			b, marshalErr := json.Marshal(body)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			payload = bytes.NewReader(b)
		}
		req, requestErr := http.NewRequest(method, addrs["paddle"]+path, payload)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		defer res.Body.Close()
		data, readErr := io.ReadAll(res.Body)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s status = %d, want %d: %s", method, path, res.StatusCode, want, data)
		}
		var result struct {
			Data  any            `json:"data"`
			Error map[string]any `json:"error"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatalf("decode %s %s response: %v: %s", method, path, err, data)
		}
		if want >= 400 && result.Error["code"] == nil {
			t.Fatalf("%s %s missing API error: %s", method, path, data)
		}
		if object, ok := result.Data.(map[string]any); ok {
			return object
		}
		return nil
	}

	// Catalog references must point at persisted resources; a failed write leaves no record.
	call("POST", "/prices", map[string]any{"product_id": "pro_missing", "unit_price": map[string]any{"amount": "4500", "currency_code": "USD"}}, 400)
	product := call("POST", "/products", map[string]any{"name": "Flight tools", "tax_category": "standard", "description": "Starter plan"}, 201)
	productID := product["id"].(string)
	if product["status"] != "active" || product["type"] != "standard" {
		t.Fatalf("created product has unexpected defaults: %#v", product)
	}
	price := call("POST", "/prices", map[string]any{"product_id": productID, "name": "Monthly", "description": "Monthly plan", "unit_price": map[string]any{"amount": "4500", "currency_code": "USD"}, "billing_cycle": map[string]any{"interval": "month", "frequency": 1}}, 201)
	priceID := price["id"].(string)
	call("GET", "/products/"+productID, nil, 200)
	call("GET", "/prices/"+priceID, nil, 200)

	preview := call("POST", "/pricing-preview", map[string]any{"items": []any{map[string]any{"price_id": priceID, "quantity": 2}}}, 200)
	details := preview["details"].(map[string]any)
	totals := details["totals"].(map[string]any)
	if totals["subtotal"] != "9000" || totals["grand_total"] != "9000" {
		t.Fatalf("preview totals = %#v, want 9000", totals)
	}

	group := call("POST", "/discount-groups", map[string]any{"name": "Spring"}, 201)
	groupID := group["id"].(string)
	group = call("PATCH", "/discount-groups/"+groupID, map[string]any{"name": "Spring sale"}, 200)
	if group["name"] != "Spring sale" {
		t.Fatalf("discount group update: %#v", group)
	}
	discount := call("POST", "/discounts", map[string]any{"description": "Ten percent", "type": "percentage", "amount": "10", "code": "SPRING10", "discount_group_id": groupID}, 201)
	discountID := discount["id"].(string)
	preview = call("POST", "/pricing-preview", map[string]any{"items": []any{map[string]any{"price_id": priceID, "quantity": 2}}, "discount_id": discountID}, 200)
	details = preview["details"].(map[string]any)
	totals = details["totals"].(map[string]any)
	if totals["discount"] != "900" || totals["grand_total"] != "8100" {
		t.Fatalf("discount preview totals = %#v, want discount 900 and total 8100", totals)
	}

	updated := call("PATCH", "/products/"+productID, map[string]any{"name": "Flight tools plus"}, 200)
	if updated["name"] != "Flight tools plus" {
		t.Fatalf("product update did not persist: %#v", updated)
	}
	call("PATCH", "/prices/"+priceID, map[string]any{"name": "Monthly updated"}, 200)
	updated = call("PATCH", "/discounts/"+discountID, map[string]any{"enabled_for_checkout": false}, 200)
	if updated["enabled_for_checkout"] != false {
		t.Fatalf("discount update did not persist: %#v", updated)
	}
	call("GET", "/discount-groups/"+groupID, nil, 200)
	call("GET", "/discounts/"+discountID, nil, 200)
	for _, path := range []string{"/products", "/prices", "/discounts", "/discount-groups"} {
		call("GET", path, nil, 200)
	}
	call("POST", "/pricing-preview", map[string]any{"items": []any{map[string]any{"price_id": priceID}}, "discount_id": discountID}, 400)
	call("GET", "/products/pro_missing", nil, 404)
}
