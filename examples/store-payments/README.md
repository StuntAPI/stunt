# Replay App Store and Google Play billing failures locally

Use this example to test your backend when checkout finishes without a client callback, delivery succeeds but its reply is lost, or an old notification arrives after a refund. Store state and notification delivery are independent. Install a snapshot to move the simulated store, then send any saved message in any order. No merchant account, public webhook or real payment is involved.

## Start a disposable run

From the repository root, build this branch and generate a new fixture directory outside the checkout. Use a synthetic UUID with `-account` if you want to bind purchases to a particular test player.

```sh
run=$(mktemp -d)
go build -o "$run/stunt" ./cmd/stunt
go build -o "$run/stores" ./examples/store-payments
cp examples/store-payments/stunt.yaml "$run/"
cd "$run"
./stores -out data
./stunt plan
./stunt up &
pid=$!
```

Wait for both local addresses to appear. The defaults are Apple on port 18950 and Play on 18951. If occupied, change the base port in the copied manifest and adjust the URLs. Keep this instance loopback-only. The fixture controls replace the entire provider snapshot, including earlier writes. The required header prevents accidental submission. It is not authentication. Use a separate run per independent test. Never place production credentials, real receipts or private user data in this example.

```sh
apple=http://127.0.0.1:18950
play=http://127.0.0.1:18951
install_snapshot() {
  curl -fsS -X PUT -H 'X-Stunt-Fixture: 1' -H 'Content-Type: application/json' \
    --data-binary "@data/$1.json" "$2"
}
install_snapshot apple-recovery "$apple/_stunt/store"
install_snapshot play-purchased "$play/_stunt/test.example.store"
curl -fsS -H "Authorization: Bearer $(cat data/apple.jwt)" "$apple/inApps/v1/transactions/1002"
curl -fsS --data-urlencode 'grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer' \
  --data-urlencode assertion@data/play.assertion "$play/token" > data/access.json
```

Use the returned `access_token` as a bearer token. For example, with jq installed, run the following in the same shell.

```sh
auth="Authorization: Bearer $(jq -r .access_token data/access.json)"
api=$play/androidpublisher/v3/applications/test.example.store
curl -fsS -H "$auth" "$api/purchases/productsv2/tokens/coins-token"
./stunt profile activate lost-ack --service play
curl -i -X POST -H "$auth" "$api/purchases/products/coins/tokens/coins-token:consume"
./stunt profile deactivate --service play
curl -fsS -H "$auth" "$api/purchases/productsv2/tokens/coins-token"
```

Expect HTTP 503 on consume. The second lookup still reports acknowledged and consumed. Restart Stunt in the same directory without seeding again to verify persistence. Obtain a fresh access token after restart. Run `kill "$pid"` to stop this instance. Delete the disposable directory once done.

## Wire a test client

- Route only the expected store hosts through a test-owned HTTP transport. Map the sandbox App Store Server API to the Apple base URL. Map both Google OAuth and Android Publisher to the Play base URL, preserving paths. Reject unexpected destinations. Never disable verification in production.
- Use `test.example.store` as the bundle and package. [Apple fixtures](../../adapters/apple-appstore-server-style/) include an offline root and a separate ES256 client key. [Play fixtures](../../adapters/google-play-publisher-style/) include an RSA client key and separate push verification key. Sample assertions and push bearer tokens last one hour. Regenerate into a fresh directory to rotate all identities.
- Each `*-push.json` is a raw request body. Replace the sample receiver paths below with your own local test endpoint. The replay command permits literal HTTP loopback addresses with explicit ports, rejects redirects and sends exactly one request. Repeating the command keeps the original event ID and signed bytes. It returns an error on an unsuccessful delivery. Use your own clock or scheduler for exact retry timing.

```sh
./stores -replay data/apple-refund-push.json -to http://127.0.0.1:9000/apple
./stores -replay data/play-partial-push.json -to http://127.0.0.1:9000/play
```

## Replay a reversal and a second refund

Install `apple-coins` first and supply `data/apple-coins.jws` to your purchase handler. Use your own local callback URL below. The [Apple reversal](https://developer.apple.com/documentation/appstoreservernotifications/notificationtype) should restore exactly the original benefit. The second refund removes it again. Replaying the older reversal at the end must not restore it twice.

```sh
for phase in coins-refund coins-reversed coins-rerefund; do
  install_snapshot "apple-$phase" "$apple/_stunt/store"
  ./stores -replay "data/apple-$phase-push.json" -to http://127.0.0.1:9000/apple
done
./stores -replay data/apple-coins-reversed-push.json -to http://127.0.0.1:9000/apple
```

For the synthetic [multi-line scenario](../../adapters/google-play-publisher-style/), install `play-multi`, submit token `multi-token` and deliver `play-multi-push.json`. Read both product lines. POST to `$api/purchases/products/gems/tokens/multi-token:consume`, then repeat for coins. Verify both states via GET `$api/purchases/productsv2/tokens/multi-token`. Install `play-multi-partial` and then `play-multi-void`, replaying the matching `-push.json` after each install. Both later snapshots assume consumption completed. One coin unit is withdrawn on the first void. The second void withdraws two more coin units and two gem units. Repeat the old partial delivery without reinstalling its snapshot. The ledger should remain unchanged.

## Failure cases and expected backend behavior

These scenarios come from provider guidance. They are not a frequency ranking. The store example exercises provider contracts. Assertions about access, balances and ownership belong in the receiving application's integration suite.

| Failure to inject | How to reproduce it | What to check |
|---|---|---|
| Payment completes while the app is closed | Install `play-pending`, then `play-purchased`. Deliver the purchased event twice. | No grant or acknowledgement while pending. The completed purchase grants once. Check [pending transactions](https://developer.android.com/google/play/billing/integrate#pending) and [one-time lifecycle](https://developer.android.com/google/play/billing/lifecycle/one-time). |
| Lost reply after fulfillment | Use the `lost-ack` walkthrough above. Restart between the write and lookup. | Reconcile existing state before retrying. Consumption also acknowledges. Check [Google verification guidance](https://developer.android.com/google/play/billing/security). |
| Partial refund followed by full void | Move from `play-purchased` to `play-partial` to `play-void`. Read the void feed with `includeQuantityBasedPartialRefund=true&maxResults=1`. Replay the older message last. | Remaining quantity goes from 3 to 2 to 0. Final void omits the quantity. Never subtract the same unit twice. Compare [void behavior](https://developers.google.com/android-publisher/voided-purchases) and [RTDN](https://developer.android.com/google/play/billing/rtdn-reference). |
| Pending replacement canceled | Load `play-pending-canceled`, deliver its push and follow the linked token. | Preserve the active predecessor. Test different line expiries with `play-active`. Compare [subscription state](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2) and [lifecycle](https://developer.android.com/google/play/billing/lifecycle/subscriptions). |
| Temporary billing failure | Use `apple-grace` then `apple-recovery`, or Play grace, hold and recovery snapshots. | Honor the signed grace date. Suspend on hold and restore after recovery. See [Apple billing](https://developer.apple.com/documentation/storekit/handling-subscriptions-billing) and [notification types](https://developer.apple.com/documentation/appstoreservernotifications/notificationtype). |
| Missed reversal or stale refund | Install `apple-refund`, then `apple-reversed` without sending the second push. Fetch history and replay the older message. | Reconcile current signed data. Preserve a second independent source of access. See [Apple history](https://developer.apple.com/documentation/appstoreserverapi/get-notification-history) and [retry behavior](https://developer.apple.com/documentation/appstoreservernotifications/responding-to-app-store-server-notifications). |
| Invalid sender or account | Use credentials from a different run, a different package or a mismatched account. Alter the signed payload before delivering it to the receiver. | Reject invalid evidence before mutating state. Check [Apple signatures](https://developer.apple.com/documentation/appstoreservernotifications/receiving-app-store-server-notifications) and [Pub/Sub authentication](https://cloud.google.com/pubsub/docs/authenticate-push-subscriptions). |
| Provider outage or quota | Activate `store-unavailable` for one service, then clear it. On Apple use `store-throttled` as well. | Back off, preserve pending work and distinguish unavailable data from an empty purchase history. [Apple Retry-After](https://developer.apple.com/documentation/appstoreserverapi/identifying-rate-limits) uses a Unix timestamp in milliseconds. |

Run `go test -race ./adapters ./examples/store-payments -run 'Test(AppleMissed|AppleConsumable|AppleRefundSequence|AppleConsumptionReport|PlayMixedSettlement|PlayInterrupted|PlayCancellation|PlayRefund|ReplayDuplicate)'` from the repository root. The tests boot both adapters, verify the nested signature chain independently and exercise HTTP requests, replay and restart.

For device checkout, store configuration, price eligibility, real certificates, deadlines, automatic renewals and actual delivery use [Apple sandbox](https://developer.apple.com/documentation/storekit/testing-in-app-purchases-with-sandbox) and [Play license testers](https://developer.android.com/google/play/billing/test). Neither this simulator nor a sandbox purchase establishes production settlement.
