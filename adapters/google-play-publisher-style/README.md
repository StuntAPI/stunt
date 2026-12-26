# Google Play Android Publisher-style simulator

Start with the [local replay walkthrough](../../examples/store-payments/). This unofficial fixture service supports server verification of synthetic one-time and subscription purchases. Keep the listener on loopback.

## Test identity

PUT a generated snapshot at `/_stunt/test.example.store` with `X-Stunt-Fixture: 1`. This replaces the entire simulated package, including prior writes and queued messages. Package access follows the snapshot issuer and public key. Use separate issuers when testing different keys. All snapshots from one run share credentials. Use the same snapshot only once when testing restart recovery.

POST the [JWT bearer grant](https://developers.google.com/identity/protocols/oauth2/service-account) to `/token` as form data. Use `play.assertion`, or sign a fresh RS256 assertion with `play-client.pem` as `publisher@example.test`, audience `https://oauth2.googleapis.com/token`, scope `https://www.googleapis.com/auth/androidpublisher` and lifetime up to one hour. Supply the returned bearer credential to Publisher requests. For push verification use `push-jwks.json`, identity `push@example.test` and audience `local-store`. Use a test verifier configured with the local keys only.

## Snapshots and operations

All paths below follow `/androidpublisher/v3/applications/test.example.store`. The [REST reference](https://developers.google.com/android-publisher/api-ref/rest) defines production behavior.

| Snapshot stem | What to exercise |
|---|---|
| `play-pending`, `play-purchased` | GET `/purchases/productsv2/tokens/coins-token`. The pending transaction has no completion time. The completed one has three units of coins. Use `play-single` as an independent one-unit alternative. |
| `play-partial`, `play-void` | One unit refunded, then the remaining two. GET `/purchases/voidedpurchases` with optional `startTime`, `endTime`, `type`, `includeQuantityBasedPartialRefund`, `maxResults` and `token`. |
| `play-multi`, `play-multi-partial`, `play-multi-void` | Token `multi-token`, order `order-multi`. Coins go from 3 to 2 to 0 refundable units. Gems go from 2 to 2 to 0. |
| `play-review` | Order `order-1` awaiting refund review, pending token `review-token`. |
| `play-installment` | Premium with two committed payments remaining. |
| `play-active` | GET `/purchases/subscriptionsv2/tokens/sub-token`. Premium and extra have different paid dates. |
| `play-grace`, `play-hold`, `play-recovered`, `play-canceled`, `play-paused`, `play-expired` | Alternative premium snapshots with a single line. Choose one to reproduce a state. Dates are relative to generation time. |
| `play-replacement`, `play-pending-canceled` | Follow `linkedPurchaseToken` from pending-token to next-token to sub-token. The pending purchase has no paid expiry. |

- POST `/purchases/products/coins/tokens/coins-token:consume` or `:acknowledge`. Consumption acknowledges too. A second consume fails. GET `/orders/order-1` or POST `/orders/order-1:refund?revoke=true`. Refunding without revocation leaves the void feed untouched.
- POST `/purchases/subscriptions/premium/tokens/sub-token:acknowledge`. For [cancellation](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/cancel), POST `/purchases/subscriptionsv2/tokens/sub-token:cancel` with `{"cancellationContext":{"cancellationType":"USER_REQUESTED_STOP_RENEWALS"}}`. For immediate [revocation](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/revoke), use `:revoke` with `{"revocationContext":{"fullRefund":{}}}`.
- Replaying a generated `-push.json` sends the original wrapped Pub/Sub body. It does not change Publisher state. One-time purchased notifications cover both the single and three-unit alternatives. Pending has no push. See [RTDN](https://developer.android.com/google/play/billing/rtdn-reference).

The mixed fixture stress-tests the [Publisher V2 array of product lines](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.productsv2). Google documents [multi-quantity checkout](https://developer.android.com/google/play/billing/integrate#multi-quantity) for the same product. The example makes no claim that live checkout supports mixed one-time SKUs. The purchase message names coins. Read the token to discover both lines. The simulator stores consumption per SKU and acknowledgement per token. When an acknowledgement reply is lost, inspect the V2 state before retrying. Check both consumption states even if the purchase has already been acknowledged.

## Reconcile a purchase

- Compare GET `/purchases/products/coins/tokens/coins-token` with the V2 lookup. GET `/orders:batchGet?orderIds=order-2&orderIds=order-1` reads both [orders](https://developers.google.com/android-publisher/api-ref/rest/v3/orders) on `play-active`. Each includes line items, amounts, service periods where applicable and processing or refund history. A missing ID fails the batch.
- POST `/orders/order-1:reviewrefund` on `play-review` with `{"pendingRefundToken":"review-token","sampleContentProvided":false,"refundPreference":"NEUTRAL","consumptionPercentageMilliunits":42000}`. [Review](https://developers.google.com/android-publisher/api-ref/rest/v3/orders/reviewrefund) records the preference. The order remains pending until a separate refund.
- Read `etag` from the subscription. POST `/purchases/subscriptionsv2/tokens/sub-token:defer` with `{"deferralContext":{"etag":"<etag>","deferDuration":"86400s","validateOnly":true}}`. Check each projected expiry before removing `validateOnly`. A stale tag returns 409. [Deferral](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/defer) shifts every line.
- Choose one revocation mode in `revocationContext`. Use `"fullRefund":{}`, `"proratedRefund":{}` or `"itemBasedRefund":{"productId":"extra"}`. The latter removes the add-on and retains premium. The simulator prorates unused service time in integer cents. For installment plans user cancellation finishes committed payments. Developer cancellation stops the next charge.

## Concurrent subscription writes

Read `etag` from [subscriptionsv2.get](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/get). Send it in the JSON body. A preview preserves the current tag. After a successful change, read again before the next write.

| Operation | Request field | Required |
|---|---|---|
| [Defer](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/defer) | `deferralContext.etag` | Yes |
| [Cancel](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/cancel) | `cancellationContext.etag` | No |
| [Revoke](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/revoke) | `revocationContext.etag` | No |

Stunt returns 409 and leaves the subscription unchanged when a supplied tag is stale. Missing the required deferral tag returns 400. These are local error mappings. The pinned Go SDK v0.299.0 exposes only the deferral tag. The HTTP tests also cover the other two request fields.

## Time and notifications

Use PUT `/_stunt/test.example.store/advance` with the fixture header and `{"seconds":259200}` to advance only this package. The offset persists. Publisher reads and writes also evaluate elapsed time. The [acknowledgement deadline](https://developer.android.com/google/play/billing/integrate#process) starts at completion. Pending purchases stay pending. Unacknowledged paid purchases are refunded and revoked after three days, with half the plan duration for prepaid subscriptions shorter than a week. Acknowledged auto-renewing subscriptions create a new order every 30 days. Cancellation preserves the paid period. Grace transitions to hold. Use the other snapshots to select recovery, pause or replacement outcomes.

Drain [RTDN](https://developer.android.com/google/play/billing/rtdn-reference) with the [local sender](../../examples/store-payments/). Read Publisher again on receipt. `play-test-push.json` and `play-review-push.json` are also available for file replay. Local time advances leave the OAuth and push credentials on real time.

Prices are illustrative USD amounts with zero tax. Calendar billing, regional tax rules, accelerated license-test timing, catalog administration, live Pub/Sub, refund adjudication and payouts need separate validation. Error reasons and pagination tokens are local to this simulator.
