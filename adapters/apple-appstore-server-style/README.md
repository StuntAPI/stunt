# App Store Server API-style simulator

Use the [store replay walkthrough](../../examples/store-payments/) to generate disposable keys, start Stunt and simulate a missed notification. This unofficial local adapter serves a synthetic sandbox customer. No Apple account is needed.

## Load a customer

PUT a generated JSON snapshot at `/_stunt/store` with `X-Stunt-Fixture: 1`. Every install replaces that customer's signed history and accepted client key. The control route is local-only by convention. Keep the listener private.

| Snapshot stem | Evidence |
|---|---|
| `apple-history` | 22 consumables and two subscription groups. Use app transaction ID 9000. |
| `apple-renewable` | Active 1002 with disposable signing authority for renewal extensions and signed test notifications. Keep this file and the Stunt state directory private. |
| `apple-purchase` | Historical initial purchase of premium, transaction 1001. Dates are in the past. |
| `apple-grace` | Failed renewal with a future grace deadline and an expired paid period. |
| `apple-recovery` | Active renewal 1002 with original transaction 1001. |
| `apple-refund`, `apple-reversed` | Revocation of 1002, then restored access to the unexpired period. |
| `apple-coins`, `apple-coins-refund` | One consumable transaction 2002 before and after a refund. |
| `apple-coins-reversed`, `apple-coins-rerefund` | Restore 2002 and issue a second refund. The owner and sale date stay fixed. Each event has a fresh UUID and a later signed date. |

The same stem with `.jws` is a signed transaction. The matching `-push.json` contains an outer V2 signed payload with separately signed transaction and, for subscriptions, renewal data. The initial consumable has no push fixture. Use `apple-root.der` as a test-only trust anchor, never as system trust. The fixture generator creates a fresh three-certificate chain on every run. Production verifiers must reject it.

## Requests

Send `Authorization: Bearer` with the contents of `apple.jwt` or sign a fresh [API token](https://developer.apple.com/documentation/appstoreserverapi/generating-json-web-tokens-for-api-requests) using `apple-client.pem`, ES256, key ID and issuer `local`, audience `appstoreconnect-v1`, bundle `test.example.store` and a lifetime up to one hour.

- GET `/inApps/v1/transactions/{id}`, `/inApps/v2/history/{id}`, `/inApps/v1/subscriptions/{id}` and `/inApps/v2/refund/lookup/{id}` read the loaded customer. Follow `revision` with the same filters, including after the last ascending page to read subsequent updates. [History](https://developer.apple.com/documentation/appstoreserverapi/get-transaction-history) supports repeated `productType`, `productId` and `subscriptionGroupIdentifier`, inclusive `startDate`, exclusive `endDate`, `inAppOwnershipType`, `revoked` and `sort`. The simulator uses signed dates for modification order. Repeat `status` to select multiple [subscription states](https://developer.apple.com/documentation/appstoreserverapi/get-all-subscription-statuses).
- POST `/inApps/v1/notifications/history` accepts numeric `startDate` and `endDate` in Unix milliseconds. Follow `paginationToken` for subsequent pages. The 30-day sandbox window filters the first attempt. Use [notification history filters](https://developer.apple.com/documentation/appstoreserverapi/notificationhistoryrequest) before paging. Filter this single customer by transaction ID or match notification type and optional subtype. `onlyFailures` excludes deliveries with a successful attempt. Manual file replay leaves history unchanged. Queued test and extension messages record the local receiver result.
- PUT `/inApps/v2/transactions/consumption/{id}` checks transaction identity, consent, delivery, sample flag and [consumption percentage rules](https://developer.apple.com/documentation/appstoreserverapi/consumptionrequest) before accepting the report with 202. It does not decide a refund.
- For [deprecated receipt verification](https://developer.apple.com/documentation/appstorereceipts/verify-receipt), POST `{"receipt-data":"c3R1bnQ=","password":"local"}` to `/verifyReceipt`. Retry status 21007 at `/sandbox/verifyReceipt`. Receipt lines follow the installed purchases, including revocations. Use `exclude-old-transactions` to request the latest renewal per chain. Malformed receipts and incorrect sandbox secrets return 21002 and 21004.

## Signed callbacks and extensions

POST `/inApps/v1/notifications/test` and poll GET `/inApps/v1/notifications/test/{testNotificationToken}`. Drain the delivery queue with the [local sender](../../examples/store-payments/). The sandbox makes one attempt. Static snapshots carry four pre-signed test messages. Use `apple-renewable` for fresh signatures. Only this snapshot includes the disposable leaf key. Stunt receives it through the fixture control and persists it locally. Neither CA private key is exported.

With `apple-renewable`, PUT `/inApps/v1/subscriptions/extend/1001` with `{"extendByDays":7,"extendReasonCode":1,"requestIdentifier":"00000000-0000-4000-8000-000000000001"}`. The [extension](https://developer.apple.com/documentation/appstoreserverapi/extend-a-subscription-renewal-date) signs an updated transaction and renewal, queues a notification and returns the effective date. Retries reuse the result. The limit is two extensions in 365 days, up to 90 days each.

For [mass extension](https://developer.apple.com/documentation/appstoreserverapi/extend-subscription-renewal-dates-for-all-active-subscribers), POST `/inApps/v1/subscriptions/extend/mass` with a fresh identifier and `"productId":"premium"`. Optional `storefrontCountryCodes` selects storefronts. GET `/inApps/v1/subscriptions/extend/mass/premium/{requestIdentifier}` returns the counts. The local operation processes the one loaded customer synchronously.

The adapter trusts fixture controls. Receivers must verify signed data. The second consumable refund is a stress case. StoreKit checkout, production order lookup, Family Sharing propagation, live OCSP, customer email, scheduled App Store billing and financial processing require separate testing.
