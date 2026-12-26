package engine

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"stuntapi.com/stunt/internal/manifest"
)

func TestPaddleMetricsAndReports(t *testing.T) {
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
	const key = "pdl_sdbx_apikey_metrics"
	day := time.Now().UTC().Format("2006-01-02")
	metricsURL := func(path string) string {
		return base + path + "?from=" + url.QueryEscape(day) + "&to=" + url.QueryEscape(day)
	}
	get := func(path string, want int) map[string]any {
		t.Helper()
		raw, status := getAuth(t, path, key)
		if status != want {
			t.Fatalf("GET %s = %d, want %d: %s", path, status, want, raw)
		}
		var body struct {
			Data  map[string]any `json:"data"`
			Error map[string]any `json:"error"`
		}
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
		if want >= 400 && body.Error["code"] == nil {
			t.Fatalf("missing API error code: %s", raw)
		}
		return body.Data
	}
	post := func(path string, body map[string]any, want int) map[string]any {
		t.Helper()
		raw, status := postJSONAuth(t, base+path, key, body)
		if status != want {
			t.Fatalf("POST %s = %d, want %d: %s", path, status, want, raw)
		}
		var result struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}

	// The metrics and report endpoints share Paddle bearer authentication.
	if _, status := getAuth(t, metricsURL("/metrics/revenue"), ""); status != 401 {
		t.Fatalf("unauthenticated metrics status = %d", status)
	}
	if _, status := getAuth(t, base+"/metrics/revenue?from=bad&to="+day, key); status != 400 {
		t.Fatal("invalid metric date range was accepted")
	}

	transaction := post("/transactions", map[string]any{
		"items": []any{map[string]any{"quantity": 2, "price": map[string]any{
			"description": "Metrics book", "tax_mode": "internal",
			"unit_price": map[string]any{"amount": "650", "currency_code": "USD"},
			"product":    map[string]any{"name": "Metrics book", "tax_category": "standard"},
		}}},
		"checkout": map[string]any{"url": "https://shop.test/checkout"},
	}, 201)
	id := transaction["id"].(string)
	post("/_stunt/transactions/"+id+"/complete", nil, 200)

	revenue := get(metricsURL("/metrics/revenue"), 200)
	points := revenue["timeseries"].([]any)
	if len(points) != 1 || points[0].(map[string]any)["amount"] != "1300" || points[0].(map[string]any)["count"] != float64(1) {
		t.Fatalf("revenue did not reflect the completed transaction: %#v", revenue)
	}
	checkout := get(metricsURL("/metrics/checkout-conversion"), 200)
	checkoutPoint := checkout["timeseries"].([]any)[0].(map[string]any)
	if checkoutPoint["completed_count"] != float64(1) || checkoutPoint["rate"] != "1" {
		t.Fatalf("checkout conversion did not reflect completed checkout: %#v", checkoutPoint)
	}
	for _, path := range []string{"/metrics/active-subscribers", "/metrics/chargebacks", "/metrics/monthly-recurring-revenue", "/metrics/monthly-recurring-revenue-change"} {
		if result := get(metricsURL(path), 200); result["timeseries"] == nil {
			t.Fatalf("%s omitted its timeseries: %#v", path, result)
		}
	}

	refund := post("/adjustments", map[string]any{"action": "refund", "type": "full", "transaction_id": id, "reason": "test"}, 201)
	if refund["status"] != "pending_approval" {
		t.Fatalf("unexpected created refund state: %#v", refund)
	}
	refundMetrics := get(metricsURL("/metrics/refunds"), 200)
	refundPoints := refundMetrics["timeseries"].([]any)
	if len(refundPoints) != 1 || refundPoints[0].(map[string]any)["amount"] != "1300" {
		t.Fatalf("refund metrics did not reflect approved adjustment: %#v", refundMetrics)
	}

	entityRaw, entityStatus := getAuth(t, base+"/metrics/explore/entities", key)
	if entityStatus != 200 {
		t.Fatalf("Explore entities = %d: %s", entityStatus, entityRaw)
	}
	var entityResponse struct {
		Data []any `json:"data"`
	}
	if err := json.Unmarshal([]byte(entityRaw), &entityResponse); err != nil || len(entityResponse.Data) == 0 {
		t.Fatalf("Explore entities response: %s (%v)", entityRaw, err)
	}
	query := post("/metrics/explore", map[string]any{
		"entity": "transactions.completed", "from": day, "to": time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02"),
		"measures": []any{map[string]any{"field": "gross_revenue", "agg": "sum"}},
	}, 200)
	series := query["series"].([]any)
	if len(series) != 1 || series[0].(map[string]any)["timeseries"].([]any)[0].(map[string]any)["measures"].(map[string]any)["sum_gross_revenue"] != "1300" {
		t.Fatalf("Explore did not reflect stored transaction: %#v", query)
	}

	filteredReport := post("/reports", map[string]any{"type": "transactions", "filters": []any{map[string]any{"name": "collection_mode", "operator": nil, "value": []any{"manual"}}}}, 201)
	if filteredReport["rows"] != float64(0) {
		t.Fatalf("report filter did not narrow stored transactions: %#v", filteredReport)
	}
	report := post("/reports", map[string]any{"type": "transactions", "filters": []any{}}, 201)
	reportID, ok := report["id"].(string)
	if !ok || report["status"] != "ready" || report["rows"] != float64(1) {
		t.Fatalf("report was not generated from transaction state: %#v", report)
	}
	reportsRaw, reportsStatus := getAuth(t, base+"/reports?status=ready", key)
	if reportsStatus != 200 {
		t.Fatalf("GET reports = %d: %s", reportsStatus, reportsRaw)
	}
	var reportsResponse struct {
		Data []any `json:"data"`
	}
	if err := json.Unmarshal([]byte(reportsRaw), &reportsResponse); err != nil || len(reportsResponse.Data) != 2 {
		t.Fatalf("report list: %s (%v)", reportsRaw, err)
	}
	loaded := get(base+"/reports/"+reportID, 200)
	if loaded["id"] != reportID {
		t.Fatalf("report retrieval returned wrong report: %#v", loaded)
	}
	download := get(base+"/reports/"+reportID+"/download-url", 200)
	if download["url"] == nil {
		t.Fatalf("report download URL missing: %#v", download)
	}
	if _, status := getAuth(t, fmt.Sprintf("%s/reports/rep_unknown", base), key); status != 404 {
		t.Fatalf("unknown report status = %d, want 404", status)
	}
}
