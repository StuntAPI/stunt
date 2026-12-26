package fixtures

import (
	"fmt"
	"time"
)

func (f *fixtures) apple() {
	key := ecKey()
	public := f.client("apple-client", key)
	jwt := signed(key, object{
		"alg": "ES256",
		"typ": "JWT",
		"kid": "local",
	}, object{
		"iss": "local",
		"bid": app,
		"aud": "appstoreconnect-v1",
		"iat": f.now.Unix(),
		"exp": f.now.Add(time.Hour).Unix(),
	})
	f.write("apple.jwt", []byte(jwt))
	sign, authority := f.appleSigner()
	var tests []string
	for i := 0; i < 4; i++ {
		tests = append(tests, sign(object{"notificationType": "TEST", "notificationUUID": fmt.Sprintf("10000000-0000-4000-8000-%012d", i), "version": "2.0", "signedDate": f.now.UnixMilli(), "data": object{"bundleId": app, "environment": "Sandbox"}}))
	}
	purchased := f.now.Add(-time.Minute).UnixMilli()
	coins := object{
		"environment": "Sandbox", "bundleId": app, "appAccountToken": f.owner,
		"productId": "coins", "transactionId": "2002", "originalTransactionId": "2002",
		"type": "Consumable", "inAppOwnershipType": "PURCHASED", "quantity": 1,
		"purchaseDate": purchased, "originalPurchaseDate": purchased, "signedDate": purchased,
	}
	coinEvents := []object{}
	for i, phase := range []struct{ name, event string }{
		{"coins", ""},
		{"coins-refund", "REFUND"},
		{"coins-reversed", "REFUND_REVERSED"},
		{"coins-rerefund", "REFUND"},
	} {
		stamp := purchased + int64(i)*15000
		coins["signedDate"] = stamp
		refunded := phase.event == "REFUND"
		if refunded {
			coins["revocationDate"] = stamp
			coins["revocationReason"] = 1
		} else {
			delete(coins, "revocationDate")
			delete(coins, "revocationReason")
		}
		info := sign(coins)
		f.write("apple-"+phase.name+".jws", []byte(info))
		if phase.event != "" {
			payload := sign(object{
				"notificationType": phase.event,
				"notificationUUID": fmt.Sprintf("00000000-0000-4000-8000-%012d", i+5),
				"version":          "2.0", "signedDate": stamp,
				"data": object{"bundleId": app, "environment": "Sandbox", "signedTransactionInfo": info},
			})
			f.save("apple-"+phase.name+"-push", object{"signedPayload": payload})
			coinEvents = append(coinEvents, object{
				"signedPayload": payload,
				"sendAttempts":  []object{{"attemptDate": stamp, "sendAttemptResult": "SUCCESS"}},
			})
		}
		f.save("apple-"+phase.name, object{
			"tests": tests, "clientKey": public, "bundleId": app, "environment": "Sandbox",
			"transactions": object{"2002": object{"signedTransactionInfo": info, "refunded": refunded}},
			"events":       coinEvents, "latest": object{},
		})
	}
	var events []object
	history := map[string]object{}
	for i, phase := range []struct {
		name, event, subtype string
		status               int
	}{
		{"purchase", "SUBSCRIBED", "INITIAL_BUY", 1},
		{"grace", "DID_FAIL_TO_RENEW", "GRACE_PERIOD", 4},
		{"recovery", "DID_RENEW", "BILLING_RECOVERY", 1},
		{"refund", "REFUND", "", 5},
		{"reversed", "REFUND_REVERSED", "", 1},
	} {
		stamp := f.now.Add(time.Duration(i-5) * time.Second).UnixMilli()
		id := "1001"
		start := f.now.AddDate(0, 0, -31)
		end := start.AddDate(0, 0, 30)
		if i >= 2 {
			id = "1002"
			start = f.now.Add(-time.Hour)
			end = start.AddDate(0, 0, 30)
		}
		if i == 1 {
			stamp = end.UnixMilli()
		}
		if i == 0 {
			stamp = start.UnixMilli()
		}
		tx := object{
			"environment":        "Sandbox",
			"bundleId":           app,
			"appAccountToken":    f.owner,
			"productId":          "premium",
			"transactionId":      id,
			"webOrderLineItemId": "400" + id, "storefront": "USA",
			"originalTransactionId":       "1001",
			"subscriptionGroupIdentifier": "10",
			"type":                        "Auto-Renewable Subscription",
			"inAppOwnershipType":          "PURCHASED",
			"purchaseDate":                start.UnixMilli(),
			"originalPurchaseDate":        f.now.AddDate(0, 0, -31).UnixMilli(),
			"expiresDate":                 end.UnixMilli(),
			"quantity":                    1,
			"signedDate":                  stamp,
		}
		if i == 3 {
			tx["revocationDate"] = stamp
			tx["revocationReason"] = 1
		}
		renewal := object{
			"environment":           "Sandbox",
			"originalTransactionId": "1001",
			"productId":             "premium",
			"autoRenewProductId":    "premium",
			"autoRenewStatus":       1,
			"signedDate":            stamp,
			"renewalDate":           end.UnixMilli(),
		}
		if i == 1 {
			renewal["gracePeriodExpiresDate"] = f.now.AddDate(0, 0, 2).UnixMilli()
			renewal["isInBillingRetryPeriod"] = true
		}
		info := sign(tx)
		renew := sign(renewal)
		history[id] = object{"signedTransactionInfo": info, "refunded": i == 3}
		data := object{
			"bundleId":              app,
			"environment":           "Sandbox",
			"status":                phase.status,
			"signedTransactionInfo": info,
			"signedRenewalInfo":     renew,
		}
		msg := object{
			"notificationType": phase.event,
			"notificationUUID": fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1),
			"version":          "2.0",
			"signedDate":       stamp,
			"data":             data,
		}
		if phase.subtype != "" {
			msg["subtype"] = phase.subtype
		}
		payload := sign(msg)
		events = append(events, object{
			"signedPayload": payload,
			"sendAttempts": []object{
				{"attemptDate": stamp, "sendAttemptResult": "SUCCESS"},
			},
		})
		f.save("apple-"+phase.name+"-push", object{"signedPayload": payload})
		f.write("apple-"+phase.name+".jws", []byte(info))
		snapshot := object{
			"tests": tests, "clientKey": public,
			"bundleId":     app,
			"environment":  "Sandbox",
			"transactions": history,
			"events":       events,
			"latest": object{
				"originalTransactionId": "1001",
				"status":                phase.status,
				"signedTransactionInfo": info,
				"signedRenewalInfo":     renew,
			},
		}
		f.save("apple-"+phase.name, snapshot)
		if phase.name == "recovery" {
			snapshot["authority"] = authority
			f.save("apple-renewable", snapshot)
		}
	}

	// Multiple subscription groups and enough distinct signed sales to page.
	txs := object{}
	chains := []object{}
	for i := 0; i < 24; i++ {
		id := fmt.Sprint(3000 + i)
		stamp := f.now.Add(time.Duration(i-24) * time.Hour).UnixMilli()
		tx := object{"environment": "Sandbox", "bundleId": app, "appAccountToken": f.owner, "appTransactionId": "9000", "transactionId": id, "originalTransactionId": id, "purchaseDate": stamp, "originalPurchaseDate": stamp, "signedDate": stamp, "inAppOwnershipType": "PURCHASED", "type": "Consumable", "quantity": 1, "productId": "coins"}
		if i >= 22 {
			group := fmt.Sprint(i)
			sku := "pass" + group
			end := stamp + 86400000
			status, renewStatus := 1, 1
			if i == 22 {
				end = stamp + 3600000
				status, renewStatus = 2, 0
			}
			tx["productId"], tx["subscriptionGroupIdentifier"], tx["type"], tx["expiresDate"] = sku, group, "Auto-Renewable Subscription", end
			renewal := sign(object{"environment": "Sandbox", "originalTransactionId": id, "productId": sku, "autoRenewProductId": sku, "autoRenewStatus": renewStatus, "signedDate": stamp, "renewalDate": end})
			chains = append(chains, object{"originalTransactionId": id, "status": status, "signedRenewalInfo": renewal})
		}
		info := sign(tx)
		txs[id] = object{"signedTransactionInfo": info}
		if i >= 22 {
			chains[len(chains)-1]["signedTransactionInfo"] = info
		}
	}
	f.save("apple-history", object{"tests": tests, "clientKey": public, "bundleId": app, "environment": "Sandbox", "transactions": txs, "chains": chains, "latest": chains[1], "events": []object{}})
}
