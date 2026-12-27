# Azure Monitor Logs Ingestion API-style receiver

`POST /dataCollectionRules/{ruleId}/streams/{stream}?api-version=2023-01-01` accepts a JSON array of records and a non-empty `Authorization: Bearer …` header. The token is checked structurally; the receiver does not validate Azure identity, audience, tenant or DCR permissions. A valid request returns `204 No Content`. `GET /_stunt/ingested` exposes accepted synthetic records for local tests.

Start the example manifest from the repository root with `env -u GOROOT go run ./cmd/stunt up --manifest examples/siem-receivers.yaml`.

This adapter models the current Logs Ingestion API upload operation documented by [Microsoft Learn](https://learn.microsoft.com/en-us/rest/api/ingestion/upload/upload?view=rest-ingestion-2023-01-01). The retired Log Analytics Data Collector API is not included.
