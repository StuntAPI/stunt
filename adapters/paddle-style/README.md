# Paddle-style Billing simulator

This unofficial adapter simulates Paddle Billing v1 on loopback. The manifest
covers all 126 HTTP operations on 87 paths in the [pinned Paddle OpenAPI
description](https://github.com/PaddleHQ/paddle-openapi/blob/c8207382fa0fa660620a02a23a6a2806ae8894fb/v1/openapi.yaml).
The event simulator recognizes all 56 webhook types. These counts measure
operation and event names. Individual request options, response fields,
state transitions and accounting rules have partial fidelity.
Use synthetic values only. See [DISCLAIMER](DISCLAIMER).

## Start a service

Save this as `stunt.yaml` and run `stunt plan`, then `stunt up`. Omit
`config` if you have no local webhook receiver.

```yaml
version: 1
network: {mode: port, base_port: 8000}
services:
  paddle:
    adapter: embedded:paddle-style
    config:
      webhook_url: http://127.0.0.1:9999/hooks
```

## Exercise checkout and refund

With curl and jq installed, run the following in a second shell.

```sh
base=http://127.0.0.1:8000
auth='Authorization: Bearer pdl_sdbx_apikey_stunt'
draft=$(curl -fsS -H "$auth" --json '{
  "items": [{"quantity": 2, "price": {
    "description": "Book", "tax_mode": "internal",
    "product": {"name": "Book", "tax_category": "standard"},
    "unit_price": {"amount": "650", "currency_code": "USD"}
  }}],
  "checkout": {"url": "https://shop.test/checkout"}
}' "$base/transactions")
echo "$draft" | jq .data.checkout
id=$(echo "$draft" | jq -er .data.id)
curl -fsS -H "$auth" -X POST "$base/_stunt/transactions/$id/complete"
curl -fsS -H "$auth" "$base/transactions/$id"
curl -fsS -H "$auth" --json "{
  \"action\":\"refund\",\"type\":\"full\",\"transaction_id\":\"$id\",
  \"reason\":\"Customer request\"
}" "$base/adjustments"
```

[Creating a transaction](https://developer.paddle.com/api-reference/transactions/create-transaction/)
returns a draft with a [payment link](https://developer.paddle.com/build/transactions/default-payment-link/)
containing `_ptxn`. Keep that URL as test data. The simulator-only completion
route stands in for Paddle.js. Calling it again returns the completed
transaction without another event.

To simulate a customer [saving a payment method](https://developer.paddle.com/api-reference/payment-methods/),
create a nonzero automatic transaction with a customer and their address.
Pass `{"save_payment_method":true}` to the completion helper. The simulator
saves one synthetic card and emits `payment_method.saved`. List it under
`/customers/{customer_id}/payment-methods`. Never submit card details.

[Full refunds](https://developer.paddle.com/build/transactions/create-transaction-adjustments/)
require a completed transaction. The create response reports `pending_approval`.
The simulator compresses the [sandbox approval delay](https://developer.paddle.com/changelog/2024/automatic-refunds-sandbox/).
Both events fire during the request. `GET /adjustments/{id}` then returns
`approved`. A second full refund fails.

## What to exercise

| Workflow | Local behavior |
| --- | --- |
| Catalog and pricing | Create products, prices, discounts and discount groups. Preview pricing before submitting a transaction. |
| Customers | Create a customer, manage addresses and businesses, inspect payment methods and request portal sessions. |
| Payments | Use inline or catalog prices, preview totals, retrieve transactions, issue credits and request full or partial refunds. |
| Subscriptions | Complete a recurring checkout, preview changes, manage trials and scheduled changes, pause, resume, cancel and inspect history. |
| Notifications | Inspect event types, create destinations, run single events or scenarios and replay deliveries. |
| Reporting | Query metrics, group Explore results and request reports from local records. |
| Account | Inspect synthetic reference data, verification and checkout domains. Change checkout settings and revoke test client tokens. |

Two helpers sit outside the pinned operations. The completion endpoint above
substitutes for the hosted checkout. `GET /adjustments/{adjustment_id}`
inspects the result directly.

## Verify signed deliveries

Set `config.webhook_url` to a trusted local receiver. Notification settings
store destination metadata. They do not redirect delivery to caller-supplied
URLs. Verify the [signature](https://developer.paddle.com/webhooks/about/signature-verification/)
against the unmodified request bytes. For the default receiver, use the public
test secret `pdl_ntfset_stunt_mock_0123456789abcdef0123456789abcdef`.
For a simulation, retrieve the setting's `endpoint_secret_key` from
`GET /notification-settings/{notification_setting_id}`.

## Check for drift

From the repository root, run `go test ./adapters ./internal/engine -run TestPaddle -count=1`.
To compare the offline inventory with a local copy of Paddle's v1 OpenAPI YAML,
set `STUNT_PADDLE_OPENAPI_SPEC` to its absolute path. The contract test compares
method/path pairs and event names. Engine tests exercise HTTP workflows,
concurrent refunds and signed deliveries.

## Limits

The adapter checks a sandbox bearer prefix. Accounts, countries, IP ranges,
verification results and download links are fixtures. No bank, DNS, payment
network or identity checks take place. Totals use simplified minor-unit math
with zero tax and fees. Currency conversion, credit accounting, proration
and report aggregates may differ from Paddle. Subscription reads apply due
changes with at most one catch-up renewal per request. Payments simulate
success. Delivery logs assume synchronous success, with no background retries.
Use Paddle's sandbox to qualify real SDKs, hosted UI, payload completeness,
failure handling and billing calculations.
