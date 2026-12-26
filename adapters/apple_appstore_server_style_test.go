package adapters_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"
)

// Verify with the generated root pinned out of band, never one taken from x5c.
func (s *stores) verify(jws string) object {
	parts := strings.Split(jws, ".")
	decode := func(text string) []byte {
		v, err := base64.RawURLEncoding.DecodeString(text)
		if err != nil {
			s.t.Fatal(err)
		}
		return v
	}
	var header struct{ X5C []string }
	if err := json.Unmarshal(decode(parts[0]), &header); err != nil {
		s.t.Fatal(err)
	}
	chain := []*x509.Certificate{}
	for _, text := range header.X5C {
		der, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			s.t.Fatal(err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			s.t.Fatal(err)
		}
		chain = append(chain, c)
	}
	if len(chain) != 3 || !bytes.Equal(chain[2].Raw, []byte(s.file("apple-root.der"))) {
		s.t.Fatal("wrong test chain")
	}
	roots, inter := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(chain[2])
	inter.AddCert(chain[1])
	if _, err := chain[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter}); err != nil {
		s.t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig := decode(parts[2])
	if len(sig) != 64 || !ecdsa.Verify(chain[0].PublicKey.(*ecdsa.PublicKey), digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		s.t.Fatal("invalid JWS")
	}
	var claims object
	if err := json.Unmarshal(decode(parts[1]), &claims); err != nil {
		s.t.Fatal(err)
	}
	return claims
}

// ===== Bad JWT, unknown transaction and rate limiting remain distinct =====
func TestAppleMissedNotification(t *testing.T) {
	s := start(t)
	s.seed("apple-refund")
	jwt := s.file("apple.jwt")
	base := s.base["apple"] + "/inApps/"
	s.call("GET", base+"v1/transactions/1002", jwt+"broken", "", 401)
	s.call("GET", base+"v1/transactions/404", jwt, "", 404)
	if err := s.server.SetServiceProfile("apple", "store-throttled"); err != nil {
		t.Fatal(err)
	}
	s.call("GET", base+"v1/transactions/1002", jwt, "", 429)
	if err := s.server.SetServiceProfile("apple", ""); err != nil {
		t.Fatal(err)
	}
	get := func(path string) object { return s.call("GET", base+path, jwt, "", 200) }
	refunds := get("v2/refund/lookup/1001")["signedTransactions"].([]any)
	if len(refunds) != 1 || s.verify(refunds[0].(string))["revocationDate"] == nil {
		t.Fatal("missing refund")
	}
	// ===== Recover a missed reversal from history and verify outer and nested signed data =====
	s.seed("apple-reversed")
	now := time.Now()
	body := fmt.Sprintf(`{"startDate":%d,"endDate":%d}`, now.Add(-time.Hour).UnixMilli(), now.UnixMilli())
	records := s.call("POST", base+"v1/notifications/history", jwt, body, 200)["notificationHistory"].([]any)
	event := s.verify(records[len(records)-1].(object)["signedPayload"].(string))
	data := event["data"].(object)
	current := get("v1/transactions/1002")["signedTransactionInfo"].(string)
	tx := s.verify(current)
	renewal := s.verify(data["signedRenewalInfo"].(string))
	if event["notificationType"] != "REFUND_REVERSED" || data["signedTransactionInfo"] != current || tx["revocationDate"] != nil || tx["originalTransactionId"] != renewal["originalTransactionId"] {
		t.Fatal("reversal diverged from current transaction")
	}
	if len(get("v2/history/1001")["signedTransactions"].([]any)) != 2 {
		t.Fatal("renewal not found from original ID")
	}
	s.call("PUT", base+"v2/transactions/consumption/1002", jwt, `{"customerConsented":false}`, 400)
}

// ===== Legacy sandbox fallback and signed consumable refund remain separate =====
func TestAppleConsumable(t *testing.T) {
	s := start(t)
	s.seed("apple-coins")
	base := s.base["apple"]
	receipt := `{"receipt-data":"c3R1bnQ=","password":"local"}`
	if s.call("POST", base+"/verifyReceipt", "", receipt, 200)["status"] != float64(21007) {
		t.Fatal("expected sandbox fallback")
	}
	if s.call("POST", base+"/sandbox/verifyReceipt", "", receipt, 200)["receipt"].(object)["bundle_id"] != app {
		t.Fatal("unexpected legacy app")
	}
	token := s.file("apple.jwt")
	path := base + "/inApps/v1/transactions/2002"
	purchase := s.verify(s.call("GET", path, token, "", 200)["signedTransactionInfo"].(string))
	if purchase["type"] != "Consumable" || purchase["purchaseDate"] == nil || purchase["originalPurchaseDate"] != purchase["purchaseDate"] {
		t.Fatal("initial consumable must carry the original purchase date")
	}
	s.seed("apple-coins-refund")
	refund := s.verify(s.call("GET", path, token, "", 200)["signedTransactionInfo"].(string))
	if refund["revocationDate"] == nil || refund["originalPurchaseDate"] != purchase["purchaseDate"] || refund["signedDate"].(float64) <= purchase["signedDate"].(float64) {
		t.Fatal("refund must preserve the purchase date and advance the signed date")
	}
}

// ===== Consumable reversals preserve the owner and each refund has a distinct delivery =====
func TestAppleRefundSequence(t *testing.T) {
	s := start(t)
	api := s.base["apple"] + "/inApps/"
	jwt := s.file("apple.jwt")
	var last float64
	ids := map[string]bool{}
	for i, name := range []string{"coins-refund", "coins-reversed", "coins-rerefund"} {
		s.seed("apple-" + name)
		var push struct{ SignedPayload string }
		if err := json.Unmarshal([]byte(s.file("apple-"+name+"-push.json")), &push); err != nil {
			t.Fatal(err)
		}
		msg := s.verify(push.SignedPayload)
		id := msg["notificationUUID"].(string)
		tx := s.verify(msg["data"].(object)["signedTransactionInfo"].(string))
		if id == "" || ids[id] || tx["transactionId"] != "2002" || tx["appAccountToken"] != "00000000-0000-4000-8000-000000000001" || tx["signedDate"].(float64) <= last {
			t.Fatalf("invalid identity or chronology at %s", name)
		}
		ids[id] = true
		last = tx["signedDate"].(float64)
		refunded := i != 1
		if (tx["revocationDate"] != nil) != refunded || (msg["notificationType"] == "REFUND") != refunded || (!refunded && msg["notificationType"] != "REFUND_REVERSED") {
			t.Fatalf("wrong effect at %s", name)
		}
		rows := s.call("GET", api+"v2/refund/lookup/2002", jwt, "", 200)["signedTransactions"].([]any)
		if (len(rows) == 1) != refunded {
			t.Fatalf("refund state disagrees at %s", name)
		}
	}
	query := func(filter string, want int) {
		t.Helper()
		body := fmt.Sprintf(`{"startDate":%d,"endDate":%d,%s}`, time.Now().Add(-time.Hour).UnixMilli(), time.Now().UnixMilli(), filter)
		rows := s.call("POST", api+"v1/notifications/history", jwt, body, 200)["notificationHistory"].([]any)
		if len(rows) != want {
			t.Fatalf("%s returned %d records, want %d", filter, len(rows), want)
		}
	}
	query(`"onlyFailures":true`, 0)
	query(`"notificationType":"REFUND"`, 2)
	query(`"transactionId":"2002"`, 3)
	query(`"transactionId":"unknown"`, 0)
}

func TestAppleConsumptionReport(t *testing.T) {
	s := start(t)
	s.seed("apple-coins")
	path := s.base["apple"] + "/inApps/v2/transactions/consumption/2002"
	report := func(percent int) string {
		return fmt.Sprintf(`{"customerConsented":true,"sampleContentProvided":false,"deliveryStatus":"UNDELIVERED_SERVER_OUTAGE","consumptionPercentage":%d}`, percent)
	}
	s.call("PUT", path, s.file("apple.jwt"), report(90000), 400)
	s.call("PUT", path, s.file("apple.jwt"), report(0), 202)
}

// ===== Multi-group status and signed history survive pagination and incremental updates =====
func TestAppleHistoryPages(t *testing.T) {
	s := start(t)
	s.seed("apple-history")
	jwt := s.file("apple.jwt")
	get := func(path string, want int) object {
		return s.call("GET", s.base["apple"]+"/inApps/"+path, jwt, "", want)
	}
	if len(get("v1/subscriptions/9000?status=2&status=1", 200)["data"].([]any)) != 2 {
		t.Fatal("lost a subscription group")
	}
	path := "v2/history/9000?productType=NON_CONSUMABLE&productType=CONSUMABLE&sort=DESCENDING"
	first := get(path, 200)
	if first["hasMore"] != true || len(first["signedTransactions"].([]any)) != 20 {
		t.Fatal("expected a full page")
	}
	cursor := first["revision"].(string)
	s.stop()
	s.boot()
	last := get(path+"&revision="+cursor, 200)
	rows := last["signedTransactions"].([]any)
	if len(rows) != 2 || s.verify(rows[1].(string))["transactionId"] != "3000" || last["hasMore"] != false {
		t.Fatal("bad continuation")
	}
	get(path+"&revoked=true&revision="+cursor, 400)
	s.seed("apple-grace")
	rev := get("v2/history/1001", 200)["revision"].(string)
	s.seed("apple-recovery")
	delta := get("v2/history/1001?revision="+rev, 200)["signedTransactions"].([]any)
	if len(delta) != 1 || s.verify(delta[0].(string))["transactionId"] != "1002" {
		t.Fatal("incremental history lost renewal")
	}
}

// ===== Failed sandbox delivery is visible in both test status and notification history =====
func TestAppleTestNotification(t *testing.T) {
	s := start(t)
	s.seed("apple-coins")
	jwt := s.file("apple.jwt")
	api := s.base["apple"] + "/inApps/v1/notifications/"
	token := s.call("POST", api+"test", jwt, "", 200)["testNotificationToken"].(string)
	queue := s.base["apple"] + "/_stunt/delivery"
	item := s.call("PUT", queue, "", "{}", 200)
	payload := item["payload"].(object)["signedPayload"].(string)
	if s.verify(payload)["notificationType"] != "TEST" {
		t.Fatal("missing signed TEST")
	}
	s.call("PUT", queue, "", `{"id":"`+token+`","status":503}`, 204)
	status := s.call("GET", api+"test/"+token, jwt, "", 200)
	if status["signedPayload"] != payload || status["sendAttempts"].([]any)[0].(object)["sendAttemptResult"] != "UNSUCCESSFUL_HTTP_RESPONSE_CODE" {
		t.Fatal("test result did not match delivered payload")
	}
	body := fmt.Sprintf(`{"startDate":%d,"endDate":%d,"onlyFailures":true}`, time.Now().Add(-time.Hour).UnixMilli(), time.Now().UnixMilli())
	if len(s.call("POST", api+"history", jwt, body, 200)["notificationHistory"].([]any)) != 1 {
		t.Fatal("failed delivery missing from history")
	}
}

// ===== Renewal extensions sign both views, deduplicate retries and enforce the annual limit =====
func TestAppleExtensions(t *testing.T) {
	s := start(t)
	s.seed("apple-renewable")
	jwt := s.file("apple.jwt")
	api := s.base["apple"] + "/inApps/v1/"
	current := func() object {
		return s.verify(s.call("GET", api+"transactions/1002", jwt, "", 200)["signedTransactionInfo"].(string))
	}
	before := current()["expiresDate"].(float64)
	path := api + "subscriptions/extend/"
	body := `{"requestIdentifier":"00000000-0000-4000-8000-000000000001","extendByDays":7,"extendReasonCode":1}`
	for i := 0; i < 2; i++ {
		if s.call("PUT", path+"1001", jwt, body, 200)["effectiveDate"] != before+7*86400000 {
			t.Fatal("extension was applied twice")
		}
	}
	row := s.call("GET", api+"subscriptions/1001", jwt, "", 200)["data"].([]any)[0].(object)["lastTransactions"].([]any)[0].(object)
	if s.verify(row["signedRenewalInfo"].(string))["renewalDate"] != current()["expiresDate"] {
		t.Fatal("renewal and transaction disagree")
	}
	mass := `{"requestIdentifier":"00000000-0000-4000-8000-000000000002","extendByDays":2,"extendReasonCode":1,"productId":"premium","storefrontCountryCodes":["USA"]}`
	id := s.call("POST", path+"mass", jwt, mass, 200)["requestIdentifier"].(string)
	if s.call("GET", path+"mass/premium/"+id, jwt, "", 200)["succeededCount"] != float64(1) || current()["expiresDate"] != before+9*86400000 {
		t.Fatal("mass extension did not reconcile")
	}
	s.call("PUT", path+"1001", jwt, strings.Replace(body, "000001", "000003", 1), 403)
}
