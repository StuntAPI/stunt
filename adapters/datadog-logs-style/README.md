# Datadog Logs API v2-style receiver

`POST /api/v2/logs` accepts an array of log objects with string `message` fields and a non-empty `DD-API-KEY` header. The value is not validated against a live account. Accepted requests return `202 Accepted`; requests with malformed entries return `400`, missing keys return `401`, and batches above 1,000 entries return `413`.

Use the simulator-only `GET /_stunt/ingested` endpoint to inspect accepted synthetic records. Start all SIEM examples with `env -u GOROOT go run ./cmd/stunt up --manifest examples/siem-receivers.yaml` from the repository root.

The path, request shape and accepted status follow Datadog's [Send logs API](https://docs.datadoghq.com/api/latest/logs/send-logs/).
