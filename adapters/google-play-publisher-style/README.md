# Google Play Android Publisher-style simulator

Start with the [local replay walkthrough](../../examples/store-payments/). This unofficial fixture service supports server verification of synthetic one-time and subscription purchases. Keep the listener on loopback.

## Test identity

PUT a generated snapshot at `/_stunt/test.example.store` with `X-Stunt-Fixture: 1`. This replaces the entire simulated package, including prior writes. All snapshots from one run share credentials. Use the same snapshot only once when testing restart recovery.

POST the [JWT bearer grant](https://developers.google.com/identity/protocols/oauth2/service-account) to `/token` as form data. Use `play.assertion`, or sign a fresh RS256 assertion with `play-client.pem` as `publisher@example.test`, audience `https://oauth2.googleapis.com/token`, scope `https://www.googleapis.com/auth/androidpublisher` and lifetime up to one hour. Supply the returned bearer credential to Publisher requests. For push verification use `push-jwks.json`, identity `push@example.test` and audience `local-store`. Use a test verifier configured with the local keys only.

## Snapshots and operations

All paths below follow `/androidpublisher/v3/applications/test.example.store`. The [REST reference](https://developers.google.com/android-publisher/api-ref/rest) defines production behavior.

| Snapshot stem | What to exercise |
|---|---|
| `play-pending`, `play-purchased` | GET `/purchases/productsv2/tokens/coins-token`. The pending transaction has no completion time. The completed one has three units of coins. Use `play-single` as an independent one-unit alternative. |
| `play-partial`, `play-void` | One unit refunded, then the remaining two. GET `/purchases/voidedpurchases` with optional `startTime`, `endTime`, `type`, `includeQuantityBasedPartialRefund`, `maxResults` and `token`. |
| `play-multi`, `play-multi-partial`, `play-multi-void` | Token `multi-token`, order `order-multi`. Coins go from 3 to 2 to 0 refundable units. Gems go from 2 to 2 to 0. |
| `play-active` | GET `/purchases/subscriptionsv2/tokens/sub-token`. Premium and extra have different paid dates. |
| `play-grace`, `play-hold`, `play-recovered`, `play-canceled`, `play-paused`, `play-expired` | Alternative premium snapshots with a single line. Choose one to reproduce a state. Dates are relative to generation time. |
| `play-replacement`, `play-pending-canceled` | Follow `linkedPurchaseToken` from pending-token to next-token to sub-token. The pending purchase has no paid expiry. |

- POST `/purchases/products/coins/tokens/coins-token:consume` or `:acknowledge`. Consumption acknowledges too. A second consume fails. GET `/orders/order-1` or POST `/orders/order-1:refund?revoke=true`. Refunding without revocation leaves the void feed untouched.
- POST `/purchases/subscriptions/premium/tokens/sub-token:acknowledge`. For [cancellation](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/cancel), POST `/purchases/subscriptionsv2/tokens/sub-token:cancel` with `{"cancellationContext":{"cancellationType":"USER_REQUESTED_STOP_RENEWALS"}}`. For immediate [revocation](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.subscriptionsv2/revoke), use `:revoke` with `{"revocationContext":{"fullRefund":{}}}`.
- Replaying a generated `-push.json` sends the original wrapped Pub/Sub body. It does not change Publisher state. One-time purchased notifications cover both the single and three-unit alternatives. Pending has no push. See [RTDN](https://developer.android.com/google/play/billing/rtdn-reference).

The mixed fixture stress-tests the [Publisher V2 array of product lines](https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.productsv2). Google documents [multi-quantity checkout](https://developer.android.com/google/play/billing/integrate#multi-quantity) for the same product. The example makes no claim that live checkout supports mixed one-time SKUs. The purchase message names coins. Read the token to discover both lines. The simulator stores consumption per SKU and acknowledgement per token. When an acknowledgement reply is lost, inspect the V2 state before retrying. Check both consumption states even if the purchase has already been acknowledged.

The simulator handles one configured package, distinct product IDs per token and a small order projection. It uses simplified errors, checks the requested cancellation mode without simulating installment billing, and only supports full subscription revocation. Voids use fixture timestamps and local cursors. Live Pub/Sub, automatic renewal and acknowledgement deadlines, arbitrary plan edits, deferred payments, catalog operations, taxes and payouts are outside this adapter.
