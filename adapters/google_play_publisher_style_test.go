package adapters_test

import (
	"net/url"
	"strings"
	"testing"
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
	s.call("POST", path+"sub-token:cancel", token, "{}", 400)
	s.call("POST", path+"sub-token:cancel", token, `{"cancellationContext":{"cancellationType":"USER_REQUESTED_STOP_RENEWALS"}}`, 204)
	after := get("sub-token")
	if after["subscriptionState"] != "SUBSCRIPTION_STATE_CANCELED" || len(after["lineItems"].([]any)) != 2 {
		t.Fatal("cancellation lost paid lines")
	}
	for i, v := range after["lineItems"].([]any) {
		if v.(object)["expiryTime"] != before["lineItems"].([]any)[i].(object)["expiryTime"] {
			t.Fatal("cancellation shortened paid period")
		}
	}
	s.call("POST", path+"sub-token:revoke", token, `{"revocationContext":{"fullRefund":{}}}`, 204)
	if get("sub-token")["subscriptionState"] != "SUBSCRIPTION_STATE_EXPIRED" {
		t.Fatal("revocation retained access")
	}
	// ===== Canceled pending replacement points to the still active token =====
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
