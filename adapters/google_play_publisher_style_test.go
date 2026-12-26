package adapters_test

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func (s *stores) oauth(assertion string, status int) string {
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	result := s.call("POST", s.base["play"]+"/token", "", form.Encode(), status)
	access, _ := result["access_token"].(string)
	return access
}

const publisher = "/androidpublisher/v3/applications/" + app
const productPath = publisher + "/purchases/productsv2/tokens/coins-token"
const consumePath = publisher + "/purchases/products/coins/tokens/coins-token:consume"

// ===== Pending payments cannot be consumed. A lost consume response survives restart =====
func TestPlayInterruptedDelivery(t *testing.T) {
	s := start(t)
	s.seed("play-pending")
	s.oauth(s.file("play.assertion")+"broken", 400)
	token := s.oauth(s.file("play.assertion"), 200)
	s.call("GET", s.base["play"]+productPath, "", "", 401)
	s.call("GET", s.base["play"]+strings.Replace(productPath, app, "other", 1), token, "", 403)
	s.call("POST", s.base["play"]+consumePath, token, "", 400)
	s.seed("play-purchased")
	s.call("POST", s.base["play"]+strings.Replace(consumePath, "coins/", "wrong/", 1), token, "", 404)
	if err := s.server.SetServiceProfile("play", "store-unavailable"); err != nil {
		t.Fatal(err)
	}
	s.call("GET", s.base["play"]+productPath, token, "", 503)
	if err := s.server.SetServiceProfile("play", "lost-ack"); err != nil {
		t.Fatal(err)
	}
	s.call("POST", s.base["play"]+consumePath, token, "", 503)
	// The write took effect despite the 503. Reconcile after restart.
	s.stop()
	s.boot()
	token = s.oauth(s.file("play.assertion"), 200)
	get := func() object { return s.call("GET", s.base["play"]+productPath, token, "", 200) }
	p := get()
	if p["acknowledgementState"] != "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED" || details(p)["consumptionState"] != "CONSUMPTION_STATE_CONSUMED" {
		t.Fatal("delivery did not survive restart")
	}
	s.call("POST", s.base["play"]+consumePath, token, "", 400)
	// ===== Partial and final voids retain distinct quantities across pages =====
	s.seed("play-partial")
	if details(get())["refundableQuantity"] != float64(2) {
		t.Fatal("partial void lost remaining units")
	}
	s.seed("play-void")
	path := s.base["play"] + publisher + "/purchases/voidedpurchases?includeQuantityBasedPartialRefund=true&maxResults=1"
	first := s.call("GET", path, token, "", 200)
	cursor := first["tokenPagination"].(object)["nextPageToken"].(string)
	second := s.call("GET", path+"&token="+cursor, token, "", 200)
	if first["voidedPurchases"].([]any)[0].(object)["voidedQuantity"] != float64(1) || second["voidedPurchases"].([]any)[0].(object)["voidedQuantity"] != nil || details(get())["refundableQuantity"] != float64(0) {
		t.Fatal("partial and final void cannot be reconciled")
	}
}

func details(p object) object {
	return p["productLineItem"].([]any)[0].(object)["productOfferDetails"].(object)
}

// ===== Cancellation keeps paid line dates. Revocation expires access =====
func TestPlayCancellationAndReplacement(t *testing.T) {
	s := start(t)
	s.seed("play-active")
	token := s.oauth(s.file("play.assertion"), 200)
	base := s.base["play"] + publisher + "/purchases/"
	s.call("POST", base+"subscriptions/premium/tokens/sub-token:acknowledge", token, "{}", 204)
	path := base + "subscriptionsv2/tokens/"
	get := func(id string) object { return s.call("GET", path+id, token, "", 200) }
	before := get("sub-token")
	if before["acknowledgementState"] != "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED" {
		t.Fatal("subscription acknowledgement missing on lookup")
	}
	s.call("POST", path+"sub-token:cancel", token, "{}", 400)
	cancel := `{"cancellationContext":{"etag":"` + before["etag"].(string) + `","cancellationType":"USER_REQUESTED_STOP_RENEWALS"}}`
	s.call("POST", path+"sub-token:cancel", token, strings.Replace(cancel, before["etag"].(string), "stale", 1), 409)
	if get("sub-token")["etag"] != before["etag"] {
		t.Fatal("failed cancellation changed subscription")
	}
	s.call("POST", path+"sub-token:cancel", token, cancel, 200)
	s.call("POST", path+"sub-token:cancel", token, cancel, 409)
	after := get("sub-token")
	if after["subscriptionState"] != "SUBSCRIPTION_STATE_CANCELED" || len(after["lineItems"].([]any)) != 2 {
		t.Fatal("cancellation lost paid lines")
	}
	for i, v := range after["lineItems"].([]any) {
		if v.(object)["expiryTime"] != before["lineItems"].([]any)[i].(object)["expiryTime"] {
			t.Fatal("cancellation shortened paid period")
		}
	}
	s.call("POST", path+"sub-token:revoke", token, `{"revocationContext":{"etag":"`+before["etag"].(string)+`","fullRefund":{}}}`, 409)
	s.call("POST", path+"sub-token:revoke", token, `{"revocationContext":{"etag":"`+after["etag"].(string)+`","fullRefund":{}}}`, 200)
	if get("sub-token")["subscriptionState"] != "SUBSCRIPTION_STATE_EXPIRED" {
		t.Fatal("revocation retained access")
	}
	// ===== Canceled pending replacement points to the still active token =====
	feed := s.call("GET", s.base["play"]+publisher+"/purchases/voidedpurchases?type=1", token, "", 200)["voidedPurchases"].([]any)
	if len(feed) != 2 || feed[1].(object)["orderId"] != "order-2" {
		t.Fatal("expected one void for both lines of the revoked renewal")
	}
	s.seed("play-pending-canceled")
	pending := get("pending-token")
	if pending["subscriptionState"] != "SUBSCRIPTION_STATE_PENDING_PURCHASE_CANCELED" || get(pending["linkedPurchaseToken"].(string))["subscriptionState"] != "SUBSCRIPTION_STATE_ACTIVE" {
		t.Fatal("pending cancellation displaced active plan")
	}
}

// ===== Refund with and without revocation affects the void feed differently =====
func TestPlayRefundAndRevocation(t *testing.T) {
	s := start(t)
	s.seed("play-single")
	token := s.oauth(s.file("play.assertion"), 200)
	base := s.base["play"] + publisher
	for _, revoke := range []string{"false", "true"} {
		s.seed("play-single")
		s.call("POST", base+"/orders/order-1:refund?revoke="+revoke, token, "", 204)
		if s.call("GET", base+"/orders/order-1", token, "", 200)["state"] != "REFUNDED" {
			t.Fatal("missing order adjustment")
		}
		voids := s.call("GET", base+"/purchases/voidedpurchases", token, "", 200)["voidedPurchases"].([]any)
		if (len(voids) == 1) != (revoke == "true") {
			t.Fatal("void feed disagrees with revoke choice")
		}
		s.call("POST", base+"/orders/order-1:refund?revoke="+revoke, token, "", 400)
	}
}

// ===== Each product settles independently and partial voids preserve other lines =====
func TestPlayMixedSettlement(t *testing.T) {
	s := start(t)
	s.seed("play-multi")
	token := s.oauth(s.file("play.assertion"), 200)
	base := s.base["play"] + publisher
	lookup := func() object { return s.call("GET", base+"/purchases/productsv2/tokens/multi-token", token, "", 200) }
	action := func(sku, verb string, status int) {
		t.Helper()
		s.call("POST", base+"/purchases/products/"+sku+"/tokens/multi-token:"+verb, token, "{}", status)
	}
	check := func(coins, gems int, used string) {
		t.Helper()
		p := lookup()
		lines := p["productLineItem"].([]any)
		if len(lines) != 2 || p["obfuscatedExternalAccountId"] != "00000000-0000-4000-8000-000000000001" {
			t.Fatal("missing account or line")
		}
		for _, item := range lines {
			sku := item.(object)["productId"].(string)
			offer := item.(object)["productOfferDetails"].(object)
			want, ok := map[string]int{"coins": coins, "gems": gems}[sku]
			if !ok || offer["refundableQuantity"] != float64(want) || (offer["consumptionState"] == "CONSUMPTION_STATE_CONSUMED") != strings.Contains(used, sku) {
				t.Fatalf("unexpected %s settlement: %v", sku, offer)
			}
		}
	}
	check(3, 2, "")
	action("other", "consume", 404)
	action("gems", "acknowledge", 204)
	check(3, 2, "")
	if err := s.server.SetServiceProfile("play", "lost-ack"); err != nil {
		t.Fatal(err)
	}
	action("gems", "consume", 503)
	if err := s.server.SetServiceProfile("play", ""); err != nil {
		t.Fatal(err)
	}
	check(3, 2, "gems")
	action("gems", "consume", 400)
	action("coins", "consume", 204)
	check(3, 2, "gems coins")
	s.seed("play-multi-partial")
	check(2, 2, "gems coins")
	if s.call("GET", base+"/orders/order-multi", token, "", 200)["state"] != "PARTIALLY_REFUNDED" {
		t.Fatal("order did not reflect partial refund")
	}
	s.call("POST", base+"/orders/order-multi:refund?revoke=true", token, "", 204)
	check(0, 0, "gems coins")
	s.seed("play-multi-void")
	check(0, 0, "gems coins")
}

// ===== Previewing a deferral leaves both items untouched and stale writes fail =====
func TestPlayDeferral(t *testing.T) {
	s := start(t)
	s.seed("play-active")
	token := s.oauth(s.file("play.assertion"), 200)
	base := s.base["play"] + publisher
	path := base + "/purchases/subscriptionsv2/tokens/sub-token"
	get := func() object { return s.call("GET", path, token, "", 200) }
	before := get()
	body := `{"deferralContext":{"etag":"` + before["etag"].(string) + `","deferDuration":"3.125s","validateOnly":true}}`
	s.call("POST", path+":defer", token, `{"deferralContext":{"deferDuration":"3s"}}`, 400)
	preview := s.call("POST", path+":defer", token, body, 200)["itemExpiryTimeDetails"].([]any)
	if len(preview) != 2 || get()["etag"] != before["etag"] {
		t.Fatal("preview modified subscription")
	}
	body = strings.Replace(body, "true", "false", 1)
	s.call("POST", path+":defer", token, body, 200)
	s.call("POST", path+":defer", token, body, 409)
	after := get()
	for i, item := range after["lineItems"].([]any) {
		old, _ := time.Parse(time.RFC3339Nano, before["lineItems"].([]any)[i].(object)["expiryTime"].(string))
		expiry := item.(object)["expiryTime"]
		if expiry != preview[i].(object)["expiryTime"] || expiry != old.Add(3125*time.Millisecond).Format(time.RFC3339Nano) {
			t.Fatal("deferral changed the wrong interval")
		}
	}
	s.call("POST", path+":revoke", token, `{"revocationContext":{"etag":"`+before["etag"].(string)+`","fullRefund":{}}}`, 409)
	s.call("POST", path+":revoke", token, `{"revocationContext":{"itemBasedRefund":{"productId":"extra"}}}`, 200)
	if len(get()["lineItems"].([]any)) != 1 {
		t.Fatal("add-on still granted")
	}
	orders := s.call("GET", base+"/orders:batchGet?orderIds=order-2&orderIds=order-1", token, "", 200)["orders"].([]any)
	if len(orders) != 2 || orders[0].(object)["state"] != "PARTIALLY_REFUNDED" {
		t.Fatal("missing add-on refund")
	}
	s.call("GET", base+"/orders:batchGet?orderIds=order-2&orderIds=missing", token, "", 404)
	s.call("POST", path+":revoke", token, `{"revocationContext":{"proratedRefund":{}}}`, 200)
	order := s.call("GET", base+"/orders/order-2", token, "", 200)
	if order["state"] != "PARTIALLY_REFUNDED" || len(order["orderHistory"].(object)["partialRefundEvents"].([]any)) != 2 {
		t.Fatal("proration counted the already refunded add-on twice")
	}
}

// ===== Acknowledgement deadlines refund completed sales and preserve pending ones =====
func TestPlayDeadlines(t *testing.T) {
	s := start(t)
	s.seed("play-pending")
	token := s.oauth(s.file("play.assertion"), 200)
	base := s.base["play"]
	advance := func() { s.call("PUT", base+"/_stunt/"+app+"/advance", "", `{"seconds":259200}`, 200) }
	state := func() any {
		return s.call("GET", base+publisher+"/purchases/products/coins/tokens/coins-token", token, "", 200)["purchaseState"]
	}
	advance()
	if state() != float64(2) {
		t.Fatal("pending payment expired")
	}
	s.seed("play-purchased")
	advance()
	if state() != float64(1) || s.call("GET", base+publisher+"/orders/order-1", token, "", 200)["state"] != "REFUNDED" {
		t.Fatal("missing automatic refund")
	}
	queue := "/_stunt/" + app + "/delivery"
	msg := s.call("PUT", base+queue, "", "{}", 200)
	report := `{"id":"` + msg["id"].(string) + `","status":503}`
	s.call("PUT", base+queue, "", report, 204)
	s.stop()
	s.boot()
	if s.call("PUT", s.base["play"]+queue, "", "{}", 200)["id"] != msg["id"] {
		t.Fatal("lost redelivery on restart")
	}
	s.call("PUT", s.base["play"]+queue, "", strings.Replace(report, ":503", ":204", 1), 204)
	s.call("PUT", s.base["play"]+queue, "", "{}", 204)
}

// ===== Installment cancellation collects committed payments before expiry =====
func TestPlayInstallments(t *testing.T) {
	s := start(t)
	s.seed("play-installment")
	token := s.oauth(s.file("play.assertion"), 200)
	base := s.base["play"]
	path := base + publisher + "/purchases/subscriptionsv2/tokens/sub-token"
	cancel := func(mode string) {
		s.call("POST", path+":cancel", token, `{"cancellationContext":{"cancellationType":"`+mode+`"}}`, 200)
	}
	cancel("USER_REQUESTED_STOP_RENEWALS")
	for i, want := range []string{"ACTIVE", "ACTIVE", "CANCELED", "EXPIRED"} {
		if i > 0 {
			s.call("PUT", base+"/_stunt/"+app+"/advance", "", `{"seconds":2592000}`, 200)
		}
		if s.call("GET", path, token, "", 200)["subscriptionState"] != "SUBSCRIPTION_STATE_"+want {
			t.Fatalf("wrong state at installment %d", i)
		}
	}
	s.seed("play-installment")
	cancel("DEVELOPER_REQUESTED_STOP_PAYMENTS")
	if s.call("GET", path, token, "", 200)["subscriptionState"] != "SUBSCRIPTION_STATE_CANCELED" {
		t.Fatal("developer cancellation retained commitment")
	}
}

// ===== A pending refund review is scoped to the order and never grants a refund by itself =====
func TestPlayReview(t *testing.T) {
	s := start(t)
	s.seed("play-review")
	token := s.oauth(s.file("play.assertion"), 200)
	path := s.base["play"] + publisher + "/orders/order-1"
	body := `{"pendingRefundToken":"review-token","sampleContentProvided":false,"refundPreference":"APPROVE","consumptionPercentageMilliunits":42000}`
	s.call("POST", path+":reviewrefund", token, strings.Replace(body, "42000", "100001", 1), 400)
	s.call("POST", path+":reviewrefund", token, body, 204)
	s.call("POST", path+":reviewrefund", token, body, 400)
	if s.call("GET", path, token, "", 200)["state"] != "PENDING_REFUND" {
		t.Fatal("preference settled a refund")
	}
}
