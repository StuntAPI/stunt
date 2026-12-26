package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"stuntapi.com/stunt/internal/manifest"
)

func TestPaddleTransactions(t *testing.T) {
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
	type obj = map[string]any
	request := func(method, path, body string) (int, string, error) {
		req, err := http.NewRequestWithContext(t.Context(), method, addrs["paddle"]+path, strings.NewReader(body))
		if err != nil {
			return 0, "", err
		}
		req.Header.Set("Authorization", "Bearer pdl_sdbx_apikey_stunt")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), err
	}
	call := func(method, path, body string, want int) any {
		t.Helper()
		status, raw, err := request(method, path, body)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Data  any
			Error obj
		}
		if status != want || json.Unmarshal([]byte(raw), &result) != nil || (want >= 400 && result.Error["code"] == nil) {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, status, want, raw)
		}
		return result.Data
	}
	get := func(path string) any { t.Helper(); return call("GET", path, "", 200) }
	create := func(path, body string) obj { t.Helper(); return call("POST", path, body, 201).(obj) }
	total := func(txn obj) any { t.Helper(); return txn["details"].(obj)["totals"].(obj)["grand_total"] }

	// Preview a mixed basket without creating a transaction.
	const inline = `{"description":"Manual","product":{"name":"Guide","tax_category":"ebooks"},"unit_price":{"amount":"250","currency_code":"USD"}}`
	const trial = `{"description":"Access","product":{"name":"Library","tax_category":"saas"},"unit_price":{"amount":"300","currency_code":"USD"},"billing_cycle":{"interval":"month","frequency":1},"trial_period":{"interval":"day","frequency":7}}`
	preview := `{"items":[{"quantity":2,"price":` + inline + `},{"quantity":1,"price":` + trial + `},{"quantity":1,"price":` + inline + `,"include_in_totals":false}],"ignore_trials":%t}`
	for ignore, want := range map[bool]string{false: "500", true: "800"} {
		doc := call("POST", "/transactions/preview", fmt.Sprintf(preview, ignore), 200).(obj)
		if _, hasID := doc["id"]; hasID || total(doc) != want {
			t.Fatalf("preview ignore_trials=%t: %v", ignore, doc)
		}
	}
	if len(get("/transactions").([]any)) != 0 {
		t.Fatal("preview persisted a transaction")
	}
	call("POST", "/transactions", `{"items":[{"price_id":"pri_missing","quantity":1}]}`, 400)
	customer := create("/customers", `{"name":"Original","email":"buyer@example.test"}`)["id"].(string)
	address := create("/customers/"+customer+"/addresses", `{"country_code":"GB","postal_code":"SW1A 1AA"}`)["id"].(string)
	party := fmt.Sprintf(`"customer_id":%q,"address_id":%q`, customer, address)
	draft := create("/transactions", `{"items":[{"price":`+inline+`,"quantity":1}]}`)
	id := draft["id"].(string)
	path := "/transactions/" + id
	call("GET", path+"/invoice", "", 400)
	ready := call("PATCH", path, `{`+party+`,"items":[{"price":`+inline+`,"quantity":2}],"discount":{"type":"percentage","amount":"10","description":"Welcome"}}`, 200).(obj)
	if ready["status"] != "ready" || total(ready) != "450" {
		t.Fatalf("ready: %v", ready)
	}
	call("PATCH", path, `{"origin":"subscription_charge"}`, 400)
	repriced := call("PATCH", path+"?include=discount", `{"items":[{"price":`+inline+`,"quantity":3}]}`, 200).(obj)
	if total(repriced) != "675" || repriced["discount"].(obj)["description"] != "Welcome" || repriced["_discount"] != nil {
		t.Fatalf("discount lost on item change: %v", repriced)
	}
	call("PATCH", path, `{"status":"billed"}`, 400)
	call("PATCH", path, `{"status":"canceled","custom_data":{}}`, 400)
	call("PATCH", path, `{"status":"canceled"}`, 200)
	call("POST", "/_stunt"+path+"/complete", "", 400)
	if rows := get("/transactions?status=canceled&customer_id=" + customer).([]any); len(rows) != 1 || rows[0].(obj)["id"] != id {
		t.Fatalf("canceled transactions: %v", rows)
	}

	// Issue and revise a manual invoice without modifying its customer.
	manual := create("/transactions", `{`+party+`,"collection_mode":"manual","billing_details":{"payment_terms":{"interval":"day","frequency":14}},"items":[{"price":`+inline+`,"quantity":2}]}`)
	id = manual["id"].(string)
	path = "/transactions/" + id
	billed := call("PATCH", path, `{"status":"billed"}`, 200).(obj)
	if billed["invoice_number"] == nil || billed["status"] != "billed" {
		t.Fatalf("billed: %v", billed)
	}
	query := url.Values{"invoice_number": {billed["invoice_number"].(string)}, "billed_at[GTE]": {billed["billed_at"].(string)}}
	if rows := get("/transactions?" + query.Encode()).([]any); len(rows) != 1 || rows[0].(obj)["id"] != id {
		t.Fatalf("invoice lookup: %v", rows)
	}
	call("PATCH", path, `{"items":[]}`, 400)
	call("POST", path+"/revise", `{"address":{"country_code":"US"}}`, 400)
	call("POST", path+"/revise", `{"customer":{"name":"Corrected"}}`, 200)
	call("POST", path+"/revise", `{"customer":{"name":"Another"}}`, 400)
	if get(path + "?include=customer").(obj)["customer"].(obj)["name"] != "Corrected" || get("/customers/" + customer).(obj)["name"] != "Original" {
		t.Fatal("invoice correction did not stay local to the transaction")
	}
	checkPDF := func(path string) {
		t.Helper()
		raw := get(path + "?disposition=inline").(obj)["url"].(string)
		link, err := url.Parse(raw)
		if err != nil || link.Scheme != "https" || !strings.HasSuffix(link.Path, ".pdf") || link.Query().Get("disposition") != "inline" || link.Query().Get("expires") == "" {
			t.Fatalf("PDF URL: %q", raw)
		}
		call("GET", path+"?disposition=invalid", "", 400)
	}
	checkPDF(path + "/invoice")
	line := billed["details"].(obj)["line_items"].([]any)[0].(obj)["id"]
	partial := func(action, amount string) string {
		return fmt.Sprintf(`{"action":%q,"transaction_id":%q,"reason":"Customer request","items":[{"item_id":%q,"type":"partial","amount":%q}]}`, action, id, line, amount)
	}
	credit := create("/adjustments", partial("credit", "50"))
	if credit["status"] != "approved" || credit["totals"].(obj)["total"] != "50" {
		t.Fatalf("credit: %v", credit)
	}
	checkPDF("/adjustments/" + credit["id"].(string) + "/credit-note")
	paid := call("POST", "/_stunt"+path+"/complete", "", 200).(obj)
	if paid["payments"].([]any)[0].(obj)["amount"] != "450" {
		t.Fatalf("credit not deducted: %v", paid)
	}
	call("POST", "/adjustments", partial("credit", "1"), 400)

	// Only one competing refund fits in the remaining 450 minor units.
	results := make(chan int, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			status, _, err := request("POST", "/adjustments", partial("refund", "300"))
			if err != nil {
				status = 0
			}
			results <- status
		}()
	}
	close(start)
	counts := map[int]int{}
	for range 2 {
		counts[<-results]++
	}
	if counts[201] != 1 || counts[400] != 1 {
		t.Fatalf("competing refund responses: %v", counts)
	}
	if rows := get("/adjustments?action=refund&transaction_id=" + id).([]any); len(rows) != 1 || rows[0].(obj)["status"] != "approved" {
		t.Fatalf("refunds: %v", rows)
	}
	included := get(path + "?include=adjustments,adjustments_totals").(obj)
	if len(included["adjustments"].([]any)) != 2 || included["adjustments_totals"].(obj)["total"] != "350" || included["details"].(obj)["adjusted_totals"].(obj)["grand_total"] != "150" {
		t.Fatalf("adjusted transaction: %v", included)
	}
}
