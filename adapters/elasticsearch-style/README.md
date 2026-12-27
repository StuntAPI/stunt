# Elasticsearch Bulk API-style receiver

The adapter accepts `POST` or `PUT /_bulk` and `/{index}/_bulk`. Requests use newline-delimited JSON with an action line and document source line for each `index` or `create` operation; the final line must end in a newline. Authentication is structurally checked as a non-empty `Authorization: ApiKey …` or `Authorization: Basic …` header. Accepted requests return `errors: false` and an `items` result for each document. The simulator caps a request at 1,000 documents.

`GET /_stunt/ingested` lists stored synthetic documents. Start the example manifest from the repository root with `env -u GOROOT go run ./cmd/stunt up --manifest examples/siem-receivers.yaml`.

The path and NDJSON request format follow Elastic's [Bulk API](https://www.elastic.co/docs/api/elasticsearch/operation/operation-bulk). Update and delete actions are outside this adapter's scope.
