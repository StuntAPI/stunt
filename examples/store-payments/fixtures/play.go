package fixtures

import (
	"encoding/base64"
	"fmt"
	"time"
)

func (f *fixtures) play() {
	key := rsaKey()
	public := f.client("play-client", key)
	header := object{"alg": "RS256", "typ": "JWT", "kid": "local"}
	start, exp := f.now.Unix(), f.now.Add(time.Hour).Unix()
	assertion := signed(key, header, object{
		"iss":   issuer,
		"scope": scope,
		"aud":   "https://oauth2.googleapis.com/token",
		"iat":   start,
		"exp":   exp,
	})
	f.write("play.assertion", []byte(assertion))
	pushKey := rsaKey()
	f.save("push-jwks", object{
		"keys": []object{
			{"kty": "RSA", "alg": "RS256", "kid": "local", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(pushKey.N.Bytes()), "e": "AQAB"},
		},
	})
	f.write("push.jwt", []byte(signed(pushKey, header, object{
		"iss":            "https://accounts.google.com",
		"sub":            "123456789",
		"email":          "push@example.test",
		"email_verified": true,
		"aud":            "local-store",
		"iat":            start,
		"exp":            exp,
	})))
	at := f.now.Add(-time.Hour)
	millis := fmt.Sprint(at.UnixMilli())
	seq := 0
	emit := func(name, variant string, body object) {
		seq++
		data := object{
			"version":         "1.0",
			"packageName":     app,
			"eventTimeMillis": fmt.Sprint(f.now.Add(time.Duration(seq-30) * time.Second).UnixMilli()),
			variant:           body,
		}
		f.save("play-"+name+"-push", object{
			"subscription": "projects/local/subscriptions/store",
			"message": object{
				"messageId":   fmt.Sprint(seq),
				"publishTime": f.now.Format(time.RFC3339),
				"data":        base64.StdEncoding.EncodeToString(encode(data)),
			},
		})
	}
	offers := object{
		"quantity":           3,
		"refundableQuantity": 3,
		"consumptionState":   "CONSUMPTION_STATE_YET_TO_BE_CONSUMED",
		"purchaseOptionId":   "standard",
	}
	product := object{
		"kind": "androidpublisher#productPurchaseV2",
		"purchaseStateContext": object{
			"purchaseState": "PENDING",
		},
		"productLineItem": []object{
			{"productId": "coins", "productOfferDetails": offers},
		},
		"testPurchaseContext": object{
			"fopType": "TEST",
		},
		"obfuscatedExternalAccountId": f.owner,
		"acknowledgementState":        "ACKNOWLEDGEMENT_STATE_PENDING",
	}
	products := object{"coins-token": product}
	subs := object{}
	state := object{"clientKey": public, "products": products, "subscriptions": subs, "voids": []object{}}
	f.save("play-pending", state)
	product["purchaseStateContext"] = object{"purchaseState": "PURCHASED"}
	product["purchaseCompletionTime"] = at.Format(time.RFC3339)
	product["orderId"] = "order-1"
	offers["quantity"], offers["refundableQuantity"] = 1, 1
	f.save("play-single", state)
	offers["quantity"], offers["refundableQuantity"] = 3, 3
	f.save("play-purchased", state)
	state["pendingReviews"] = object{"order-1": "review-token"}
	f.save("play-review", state)
	delete(state, "pendingReviews")
	emit("purchased", "oneTimeProductNotification", object{
		"version":          "1.0",
		"notificationType": 1,
		"purchaseToken":    "coins-token",
		"sku":              "coins",
	})
	offers["consumptionState"] = "CONSUMPTION_STATE_CONSUMED"
	product["acknowledgementState"] = "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED"
	var voids []object
	for i, name := range []string{"partial", "void"} {
		v := object{
			"orderId":            "order-1",
			"purchaseToken":      "coins-token",
			"purchaseTimeMillis": millis,
			"voidedTimeMillis":   fmt.Sprint(f.now.Add(time.Duration(i-2) * time.Minute).UnixMilli()),
			"voidedSource":       1,
			"voidedReason":       0,
		}
		if i == 0 {
			v["voidedQuantity"] = 1
			offers["refundableQuantity"] = 2
		} else {
			offers["refundableQuantity"] = 0
			product["purchaseStateContext"] = object{"purchaseState": "CANCELLED"}
		}
		voids = append(voids, v)
		state["voids"] = voids
		f.save("play-"+name, state)
		emit(name, "voidedPurchaseNotification", object{
			"purchaseToken": "coins-token",
			"orderId":       "order-1",
			"productType":   2,
			"refundType":    2 - i,
		})
	}
	for _, p := range []struct {
		name, status string
		event        int
	}{
		{"active", "ACTIVE", 4},
		{"grace", "IN_GRACE_PERIOD", 6},
		{"hold", "ON_HOLD", 5},
		{"recovered", "ACTIVE", 1},
		{"canceled", "CANCELED", 3},
		{"paused", "PAUSED", 10},
		{"expired", "EXPIRED", 13},
		{"replacement", "ACTIVE", 4},
		{"pending-canceled", "PENDING_PURCHASE_CANCELED", 20},
	} {
		token := "sub-token"
		end := f.now.AddDate(0, 0, 30)
		if p.status == "ON_HOLD" || p.status == "EXPIRED" || p.status == "PAUSED" {
			end = f.now.Add(-time.Minute)
		}
		if p.name == "grace" {
			end = f.now.AddDate(0, 0, 2)
		}
		line := object{
			"productId":               "premium",
			"expiryTime":              end.Format(time.RFC3339),
			"latestSuccessfulOrderId": "order-2",
			"autoRenewingPlan": object{
				"autoRenewEnabled": p.status != "CANCELED" && p.status != "EXPIRED",
			},
			"offerDetails": object{
				"basePlanId": "monthly",
				"offerId":    "intro",
			},
		}
		sub := object{
			"kind":              "androidpublisher#subscriptionPurchaseV2",
			"subscriptionState": "SUBSCRIPTION_STATE_" + p.status,
			"testPurchase":      object{},
			"startTime":         at.Format(time.RFC3339),
			"lineItems": []object{
				line,
			},
			"acknowledgementState": "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED",
			"externalAccountIdentifiers": object{
				"obfuscatedExternalAccountId": f.owner,
			},
		}
		if p.name == "active" {
			sub["acknowledgementState"] = "ACKNOWLEDGEMENT_STATE_PENDING"
			sub["lineItems"] = []object{
				line,
				{"productId": "extra", "expiryTime": end.Add(-time.Hour).Format(time.RFC3339), "latestSuccessfulOrderId": "order-2", "autoRenewingPlan": object{
					"autoRenewEnabled": true,
				}, "offerDetails": object{
					"basePlanId": "monthly",
				}},
			}
		}
		if p.name == "replacement" {
			token = "next-token"
			sub["linkedPurchaseToken"] = "sub-token"
			line["latestSuccessfulOrderId"] = "order-3"
			sub["acknowledgementState"] = "ACKNOWLEDGEMENT_STATE_PENDING"
		}
		if p.name == "pending-canceled" {
			token = "pending-token"
			sub["linkedPurchaseToken"] = "next-token"
			delete(sub, "startTime")
			delete(line, "expiryTime")
			delete(line, "latestSuccessfulOrderId")
			sub["acknowledgementState"] = "ACKNOWLEDGEMENT_STATE_PENDING"
		}
		subs[token] = sub
		f.save("play-"+p.name, state)
		emit(p.name, "subscriptionNotification", object{"version": "1.0", "notificationType": p.event, "purchaseToken": token})
	}

	installment := object{"initialCommittedPaymentsCount": 3, "remainingCommittedPaymentsCount": 2}
	line := object{"productId": "premium", "expiryTime": f.now.AddDate(0, 0, 30).Format(time.RFC3339), "latestSuccessfulOrderId": "order-2", "autoRenewingPlan": object{"autoRenewEnabled": true, "installmentDetails": installment}, "offerDetails": object{"basePlanId": "installments"}}
	sub := object{"kind": "androidpublisher#subscriptionPurchaseV2", "subscriptionState": "SUBSCRIPTION_STATE_ACTIVE", "acknowledgementState": "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED", "startTime": at.Format(time.RFC3339), "lineItems": []object{line}, "externalAccountIdentifiers": object{"obfuscatedExternalAccountId": f.owner}, "testPurchase": object{}}
	f.save("play-installment", object{"clientKey": public, "products": object{}, "voids": []object{}, "subscriptions": object{"sub-token": sub}})
	emit("review", "pendingRefundReviewNotification", object{"version": "1.0", "pendingRefundToken": "review-token", "orderId": "order-1", "refundReason": 7, "obfuscatedAccountId": f.owner})
	emit("test", "testNotification", object{"version": "1.0"})
	f.mixedPurchase(public, at, emit)
}

// Exercise a multi-line Publisher response without assuming a device supports
// a mixed cart. The RTDN is a lookup hint, never a list of the granted lines.
func (f *fixtures) mixedPurchase(public string, at time.Time, emit func(string, string, object)) {
	const token, order = "multi-token", "order-multi"
	voids := []object{}
	for i, phase := range []struct {
		name        string
		coins, gems int
	}{
		{"multi", 3, 2}, {"multi-partial", 2, 2}, {"multi-void", 0, 0},
	} {
		consumption := "CONSUMPTION_STATE_YET_TO_BE_CONSUMED"
		ack := "ACKNOWLEDGEMENT_STATE_PENDING"
		state := "PURCHASED"
		if i > 0 {
			consumption = "CONSUMPTION_STATE_CONSUMED"
			ack = "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED"
			v := object{
				"orderId": order, "purchaseToken": token, "purchaseTimeMillis": fmt.Sprint(at.UnixMilli()),
				"voidedTimeMillis": fmt.Sprint(f.now.Add(time.Duration(i-3) * time.Minute).UnixMilli()),
				"voidedSource":     1, "voidedReason": 0,
			}
			if i == 1 {
				v["voidedQuantity"] = 1
			} else {
				state = "CANCELLED"
			}
			voids = append(voids, v)
			emit(phase.name, "voidedPurchaseNotification", object{
				"purchaseToken": token, "orderId": order, "productType": 2, "refundType": 3 - i,
			})
		} else {
			emit(phase.name, "oneTimeProductNotification", object{
				"version": "1.0", "notificationType": 1, "purchaseToken": token, "sku": "coins",
			})
		}
		line := func(sku string, count, left int) object {
			return object{"productId": sku, "productOfferDetails": object{
				"quantity": count, "refundableQuantity": left, "consumptionState": consumption, "purchaseOptionId": "standard",
			}}
		}
		purchase := object{
			"kind": "androidpublisher#productPurchaseV2", "orderId": order, "testPurchaseContext": object{"fopType": "TEST"},
			"purchaseStateContext": object{"purchaseState": state}, "purchaseCompletionTime": at.Format(time.RFC3339),
			"obfuscatedExternalAccountId": f.owner, "acknowledgementState": ack,
			"productLineItem": []object{line("coins", 3, phase.coins), line("gems", 2, phase.gems)},
		}
		f.save("play-"+phase.name, object{
			"clientKey": public, "products": object{token: purchase}, "subscriptions": object{}, "voids": voids,
		})
	}
}
