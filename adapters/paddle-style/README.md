# Paddle-style Billing simulator

This unofficial adapter exercises one-time checkout and full refunds locally.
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

[Full refunds](https://developer.paddle.com/build/transactions/create-transaction-adjustments/)
require a completed transaction. The create response reports `pending_approval`.
The simulator compresses the [sandbox approval delay](https://developer.paddle.com/changelog/2024/automatic-refunds-sandbox/).
Both events fire during the request. `GET /adjustments/{id}` then returns
`approved`. A second full refund fails.

## Webhooks and limits

The adapter emits `transaction.created`, `transaction.completed`,
`adjustment.created` and `adjustment.updated`. Verify
[`Paddle-Signature`](https://developer.paddle.com/webhooks/about/signature-verification/)
against the raw bytes using this public, local-only secret
`pdl_ntfset_stunt_mock_0123456789abcdef0123456789abcdef`.

The simulator checks the sandbox bearer prefix only. It accepts a single
inline tax-inclusive item, a positive integral quantity, an explicit HTTPS
checkout URL without query or fragment, and optional `custom_data`.
Totals use the supplied minor units. Responses and events expose a subset
of fields. Catalog lookup, subscriptions, tax calculation, domain approval,
partial refunds, manual collection and delivery retries are outside this flow.
