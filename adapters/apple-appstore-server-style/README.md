# App Store Server API-style simulator

Use the [store replay walkthrough](../../examples/store-payments/) to generate disposable keys, start Stunt and simulate a missed notification. This unofficial local adapter serves a synthetic sandbox customer. No Apple account is needed.

## Load a customer

PUT a generated JSON snapshot at `/_stunt/store` with `X-Stunt-Fixture: 1`. Every install replaces that customer's signed history and accepted client key. The control route is local-only by convention. Keep the listener private.

| Snapshot stem | Evidence |
|---|---|
| `apple-purchase` | Historical initial purchase of premium, transaction 1001. Dates are in the past. |
| `apple-grace` | Failed renewal with a future grace deadline and an expired paid period. |
| `apple-recovery` | Active renewal 1002 with original transaction 1001. |
| `apple-refund`, `apple-reversed` | Revocation of 1002, then restored access to the unexpired period. |
| `apple-coins`, `apple-coins-refund` | One consumable transaction 2002 before and after a refund. |
| `apple-coins-reversed`, `apple-coins-rerefund` | Restore 2002 and issue a second refund. The owner and sale date stay fixed. Each event has a fresh UUID and a later signed date. |

The same stem with `.jws` is a signed transaction. The matching `-push.json` contains an outer V2 signed payload with separately signed transaction and, for subscriptions, renewal data. The initial consumable has no push fixture. Use `apple-root.der` as a test-only trust anchor, never as system trust. The fixture generator creates a fresh three-certificate chain on every run. Production verifiers must reject it.

## Requests

Send `Authorization: Bearer` with the contents of `apple.jwt` or sign a fresh [API token](https://developer.apple.com/documentation/appstoreserverapi/generating-json-web-tokens-for-api-requests) using `apple-client.pem`, ES256, key ID and issuer `local`, audience `appstoreconnect-v1`, bundle `test.example.store` and a lifetime up to one hour.

- GET `/inApps/v1/transactions/{id}`, `/inApps/v2/history/{id}`, `/inApps/v1/subscriptions/{id}` and `/inApps/v2/refund/lookup/{id}` read the loaded customer. History and refund pages use `revision`. Status accepts a single `status`.
- POST `/inApps/v1/notifications/history` accepts numeric `startDate` and `endDate` in Unix milliseconds. Follow `paginationToken` for subsequent pages. Dates filter the first simulated attempt. Use [notification history filters](https://developer.apple.com/documentation/appstoreserverapi/notificationhistoryrequest) before paging. Filter this single customer by transaction ID or match notification type and optional subtype. `onlyFailures` excludes deliveries with a successful attempt. The delivery records are synthetic snapshots independent of manual replay.
- PUT `/inApps/v2/transactions/consumption/{id}` checks transaction identity, consent, delivery, sample flag and [consumption percentage rules](https://developer.apple.com/documentation/appstoreserverapi/consumptionrequest) before accepting the report with 202. It does not decide a refund.
- For [deprecated receipt verification](https://developer.apple.com/documentation/appstorereceipts/verify-receipt), POST `{"receipt-data":"c3R1bnQ=","password":"local"}` to `/verifyReceipt`. Retry status 21007 at `/sandbox/verifyReceipt`. Expect one fixed legacy line, distinct from signed purchases. Malformed receipts and incorrect sandbox secrets return 21002 and 21004.

The [official API](https://developer.apple.com/documentation/appstoreserverapi) supports more operations and filters. Here pages are numeric offsets over the current snapshot, with no cursor binding or retention enforcement. One subscription group, synthetic IDs and fixture dates are intentional. The adapter trusts the installed fixture. The consuming application verifies signed data. The second consumable refund is a synthetic replay stress case. It does not imply a guarantee of how often the App Store can reverse a decision. No live OCSP, production, test-notification service, automated retries, StoreKit checkout, or financial processing is performed.
