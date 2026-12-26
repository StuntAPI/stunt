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
