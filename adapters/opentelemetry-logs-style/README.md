# OpenTelemetry OTLP/HTTP logs receiver

`POST /v1/logs` accepts the JSON-encoded OTLP `ExportLogsServiceRequest` shape (`resourceLogs` with optional `scopeLogs`) and returns an empty JSON `ExportLogsServiceResponse` with status `200`. The receiver does not require authentication, matching OTLP's transport-neutral default. It supports JSON only; binary Protobuf, gzip, traces and metrics are outside this adapter's scope.

`GET /_stunt/ingested` is a simulator-only inspection route. Start the example manifest from the repository root with `env -u GOROOT go run ./cmd/stunt up --manifest examples/siem-receivers.yaml`.

The protocol version and logs route follow the [OpenTelemetry Protocol specification](https://opentelemetry.io/docs/specs/otlp/).
