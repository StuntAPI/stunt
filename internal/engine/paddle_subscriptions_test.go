package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stuntapi.com/stunt/internal/manifest"
	"stuntapi.com/stunt/internal/primitives/clock"
)

func TestPaddleSubscriptions(t *testing.T) {
	dir, err := filepath.Abs("../../adapters/paddle-style")
	if err != nil {
		t.Fatal(err)
	}
	vc := clock.NewVirtualClock(time.Date(2028, 1, 31, 8, 9, 0, 0, time.UTC))
	e, err := New(&manifest.Manifest{Path: filepath.Join(t.TempDir(), "stunt.yaml"), Version: 1,
		Network: manifest.Network{Mode: "port"}, Services: map[string]manifest.Service{"paddle": {Adapter: dir}}}, WithClock(vc))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	addrs, stop, err := e.ServeForTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	type obj = map[string]any
	call := func(method, path, body string, want int) any {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, addrs["paddle"]+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if want != 401 {
			req.Header.Set("Authorization", "Bearer pdl_sdbx_apikey_stunt")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			Data  any
			Error any
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatalf("%s %s: %d %v", method, path, resp.StatusCode, err)
		}
		problem, _ := result.Error.(obj)
		if resp.StatusCode != want || want >= 400 && problem["code"] == nil {
			t.Fatalf("%s %s: got %d want %d, error %v", method, path, resp.StatusCode, want, result.Error)
		}
		return result.Data
	}
	get := func(path string) any { t.Helper(); return call("GET", path, "", 200) }
	call("GET", "/subscriptions", "", 401)
	call("GET", "/subscriptions/sub_missing", "", 404)
	// ===== complete a recurring checkout once, then activate the trial =====
	customer := call("POST", "/customers", `{"email":"subscription@example.test"}`, 201).(obj)["id"].(string)
	address := call("POST", "/customers/"+customer+"/addresses", `{"country_code":"GB","postal_code":"SW1A 1AA"}`, 201).(obj)["id"]
	product := call("POST", "/products", `{"name":"Sample plan","tax_category":"standard"}`, 201).(obj)["id"]
	price := func(cycle string) string {
		t.Helper()
		return call("POST", "/prices", fmt.Sprintf(`{"description":"Plan","product_id":%q,"unit_price":{"amount":"500","currency_code":"USD"},"tax_mode":"internal"%s}`, product, cycle), 201).(obj)["id"].(string)
	}
	plan := price(`,"billing_cycle":{"frequency":1,"interval":"month"},"trial_period":{"frequency":7,"interval":"day"}`)
	fee := price("")
	txn := call("POST", "/transactions", fmt.Sprintf(`{"items":[{"price_id":%q,"quantity":1}],"customer_id":%q,"address_id":%q}`, plan, customer, address), 201).(obj)["id"].(string)
	complete := "/_stunt/transactions/" + txn + "/complete"
	id, ok := call("POST", complete, "", 200).(obj)["subscription_id"].(string)
	if !ok || !strings.HasPrefix(id, "sub_") {
		t.Fatal("recurring checkout did not create subscription")
	}
	if call("POST", complete, "", 200).(obj)["subscription_id"] != id || len(get("/subscriptions?price_id="+plan+"&status=trialing").([]any)) != 1 {
		t.Fatal("checkout retry changed the subscription")
	}
	path := "/subscriptions/" + id
	post := func(action, body string) obj { t.Helper(); return call("POST", path+"/"+action, body, 200).(obj) }
	active := post("activate", "")
	if active["status"] != "active" || active["first_billed_at"] == nil || active["next_billed_at"] != "2028-02-29T08:09:00Z" {
		t.Fatalf("activation: %v", active)
	}
	call("POST", path+"/activate", "", 400)
	// ===== preview, commit and inspect grouped changes =====
	items := fmt.Sprintf(`{"items":[{"price_id":%q,"quantity":2}]`, plan)
	call("PATCH", path, items+"}", 400)
	vc.Advance(29 * 12 * time.Hour)
	prorated := call("PATCH", path+"/preview", items+`,"proration_billing_mode":"prorated_immediately"}`, 200).(obj)
	if prorated["update_summary"].(obj)["result"].(obj)["amount"] != "250" || prorated["immediate_transaction"].(obj)["details"].(obj)["totals"].(obj)["grand_total"] != "250" {
		t.Fatalf("half-cycle upgrade: %v", prorated)
	}
	update := items + `,"proration_billing_mode":"do_not_bill","custom_data":{"tier":"team"}}`
	preview := call("PATCH", path+"/preview", update, 200).(obj)
	qty := func(sub obj) any { return sub["items"].([]any)[0].(obj)["quantity"] }
	if qty(preview) != float64(2) || preview["next_transaction"] == nil || qty(get(path).(obj)) != float64(1) {
		t.Fatalf("preview: %v", preview)
	}
	if qty(call("PATCH", path, update, 200).(obj)) != float64(2) {
		t.Fatal("quantity update missing")
	}
	history := get(path + "/history?action=subscription_item_quantity_updated,subscription_custom_data_updated").([]any)
	if len(history) != 2 || history[0].(obj)["group_id"] != history[1].(obj)["group_id"] {
		t.Fatalf("history %v", history)
	}
	// ===== keep one-off charges out of recurring prices =====
	charge := func(when, price string) string {
		return fmt.Sprintf(`{"items":[{"price_id":%q,"quantity":1}],"effective_from":%q}`, price, when)
	}
	call("POST", path+"/charge", charge("immediately", plan), 400)
	if post("charge/preview", charge("immediately", fee))["immediate_transaction"] == nil {
		t.Fatal("missing immediate preview")
	}
	call("POST", path+"/charge", charge("next_billing_period", fee), 201)
	included := get(path + "?include=next_transaction,recurring_transaction_details").(obj)
	total := func(details any) any { return details.(obj)["totals"].(obj)["total"] }
	if total(included["next_transaction"].(obj)["details"]) != "1500" || total(included["recurring_transaction_details"]) != "1000" {
		t.Fatalf("charge totals: %v", included)
	}
	call("POST", path+"/charge", charge("immediately", fee), 201)
	payment := get(path + "/update-payment-method-transaction").(obj)
	if payment["subscription_id"] != id || total(payment["details"]) != "0" || payment["checkout"] == nil {
		t.Fatalf("payment: %v", payment)
	}
	// ===== distinguish future changes from immediate transitions =====
	scheduled := post("pause", "{}")
	if scheduled["status"] != "active" || scheduled["scheduled_change"].(obj)["action"] != "pause" {
		t.Fatalf("schedule: %v", scheduled)
	}
	end, err := time.Parse(time.RFC3339, scheduled["next_billed_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	later := end.AddDate(0, 0, 1).Format(time.RFC3339)
	if post("resume", fmt.Sprintf(`{"effective_from":%q}`, later))["scheduled_change"].(obj)["resume_at"] != later {
		t.Fatal("resume date missing")
	}
	vc.Advance(end.Sub(vc.Now()))
	if get(path).(obj)["status"] != "paused" {
		t.Fatal("scheduled pause did not take effect")
	}
	vc.Advance(24 * time.Hour)
	if get(path).(obj)["status"] != "active" {
		t.Fatal("scheduled resume did not take effect")
	}
	const now = `{"effective_from":"immediately"}`
	if post("pause", now)["status"] != "paused" {
		t.Fatal("pause failed")
	}
	call("POST", path+"/cancel", "{}", 400)
	if post("resume", "{}")["status"] != "active" {
		t.Fatal("resume failed")
	}
	if post("cancel", "{}")["status"] != "active" {
		t.Fatal("early cancellation")
	}
	call("PATCH", path, `{"scheduled_change":null}`, 200)
	if post("cancel", now)["status"] != "canceled" || get(path).(obj)["next_billed_at"] != nil {
		t.Fatal("cancellation failed")
	}
	call("POST", path+"/resume", "{}", 400)
	if rows := get(path + "/history?per_page=1").([]any); len(rows) != 1 || rows[0].(obj)["detail"].(obj)["action"] != "subscription_canceled" {
		t.Fatalf("latest history: %v", rows)
	}
}
