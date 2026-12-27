# Splunk HEC-style receiver

This local adapter accepts JSON event requests at `POST /services/collector/event` and lists captured synthetic events at `GET /_stunt/ingested` (a simulator-only route). HEC authentication is structurally checked as `Authorization: Splunk <non-empty-token>`; no real token is needed.

An event can be a JSON object with an `event` field, a JSON array of those objects, or a concatenated stream of JSON event objects. The adapter returns HEC's `{"text":"Success","code":0}` response on acceptance. Raw HEC events and indexer acknowledgements are outside this adapter's scope.

Start the receiver with the example manifest at the repository root using `env -u GOROOT go run ./cmd/stunt up --manifest examples/siem-receivers.yaml`.

The route and response follow Splunk's [HTTP Event Collector JSON event format](https://help.splunk.com/en/splunk-enterprise/get-data-in/collect-http-event-data/format-events-for-http-event-collector).
