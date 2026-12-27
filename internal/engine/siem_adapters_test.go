package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"stuntapi.com/stunt/internal/manifest"
)

func TestSIEMHTTPReceiverAdapters(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "adapters"))
	if err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	services := map[string]manifest.Service{}
	for _, name := range []string{"azure-monitor-logs", "datadog-logs", "elasticsearch", "opentelemetry-logs", "splunk-hec"} {
		adapterName := name + "-style"
		services[name] = manifest.Service{Adapter: filepath.Join(root, adapterName)}
	}
	m := &manifest.Manifest{Path: filepath.Join(stateDir, "stunt.yaml"), Version: 1, Network: manifest.Network{Mode: "port", BasePort: 0}, Services: services}
	e, err := New(m)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer e.Close()
	addrs, cancel, err := e.ServeForTest(context.Background())
	if err != nil {
		t.Fatalf("ServeForTest: %v", err)
	}
	defer cancel()

	call := func(service, method, path, body string, headers map[string]string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, addrs[service]+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := headers["Content-Type"]; !ok {
			req.Header.Set("Content-Type", "application/json")
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, data
	}
	decode := func(t *testing.T, data []byte) map[string]any {
		t.Helper()
		var value map[string]any
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatalf("decode response %s: %v", data, err)
		}
		return value
	}

	t.Run("Splunk HEC JSON event", func(t *testing.T) {
		resp, _ := call("splunk-hec", http.MethodPost, "/services/collector/event", `{"event":{"message":"login"}}`, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("missing token status=%d", resp.StatusCode)
		}
		resp, data := call("splunk-hec", http.MethodPost, "/services/collector/event", `[{"event":{"message":"login"}},{"event":"logout","sourcetype":"auth"}]`, map[string]string{"Authorization": "Splunk synthetic-hec-token"})
		body := decode(t, data)
		if resp.StatusCode != http.StatusOK || body["text"] != "Success" || body["code"] != float64(0) {
			t.Fatalf("HEC response status=%d body=%v", resp.StatusCode, body)
		}
		stream := `{"event":{"id":"a"}}{"event":{"id":"b"}}`
		resp, data = call("splunk-hec", http.MethodPost, "/services/collector/event", stream, map[string]string{"Authorization": "Splunk synthetic-hec-token"})
		body = decode(t, data)
		if resp.StatusCode != http.StatusOK || body["code"] != float64(0) {
			t.Fatalf("concatenated HEC events status=%d body=%v", resp.StatusCode, body)
		}
		resp, _ = call("splunk-hec", http.MethodPost, "/services/collector/event", `{"event":`, map[string]string{"Authorization": "Splunk synthetic-hec-token"})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("malformed HEC stream status=%d", resp.StatusCode)
		}
	})

	t.Run("Datadog Logs v2", func(t *testing.T) {
		resp, _ := call("datadog-logs", http.MethodPost, "/api/v2/logs", `[{"message":"synthetic alert","service":"gateway"}]`, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("missing key status=%d", resp.StatusCode)
		}
		resp, data := call("datadog-logs", http.MethodPost, "/api/v2/logs", `[{"message":"synthetic alert","service":"gateway"}]`, map[string]string{"DD-API-KEY": "synthetic-datadog-key"})
		if resp.StatusCode != http.StatusAccepted || len(data) != 0 {
			t.Fatalf("Datadog response status=%d body=%s", resp.StatusCode, data)
		}
		resp, _ = call("datadog-logs", http.MethodPost, "/api/v2/logs", `[{"message":7}]`, map[string]string{"DD-API-KEY": "synthetic-datadog-key"})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid Datadog record status=%d", resp.StatusCode)
		}
	})

	t.Run("OTLP HTTP JSON logs", func(t *testing.T) {
		resp, data := call("opentelemetry-logs", http.MethodPost, "/v1/logs", `{"resourceLogs":[{"scopeLogs":[]}]}`, nil)
		if resp.StatusCode != http.StatusOK || string(data) != "{}" {
			t.Fatalf("OTLP response status=%d body=%s", resp.StatusCode, data)
		}
		resp, data = call("opentelemetry-logs", http.MethodPost, "/v1/logs", `{}`, nil)
		if resp.StatusCode != http.StatusOK || string(data) != "{}" {
			t.Fatalf("empty OTLP request status=%d body=%s", resp.StatusCode, data)
		}
		resp, _ = call("opentelemetry-logs", http.MethodPost, "/v1/logs", `{}`, map[string]string{"Content-Type": "application/x-protobuf"})
		if resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("binary payload status=%d", resp.StatusCode)
		}
	})

	t.Run("Elasticsearch bulk NDJSON", func(t *testing.T) {
		body := "{\"index\":{\"_index\":\"siem-test\",\"_id\":\"event-1\"}}\n{\"message\":\"synthetic alert\"}\n"
		headers := map[string]string{"Authorization": "ApiKey synthetic-elastic-key", "Content-Type": "application/x-ndjson"}
		resp, _ := call("elasticsearch", http.MethodPost, "/_bulk", body, map[string]string{"Content-Type": "application/x-ndjson"})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("missing Elastic credential status=%d", resp.StatusCode)
		}
		resp, data := call("elasticsearch", http.MethodPost, "/_bulk", body, headers)
		result := decode(t, data)
		items, _ := result["items"].([]any)
		if resp.StatusCode != http.StatusOK || result["errors"] != false || len(items) != 1 {
			t.Fatalf("bulk response status=%d body=%v", resp.StatusCode, result)
		}
		resp, _ = call("elasticsearch", http.MethodPost, "/_bulk", strings.TrimSuffix(body, "\n"), headers)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("unterminated NDJSON status=%d", resp.StatusCode)
		}
	})

	t.Run("Azure Monitor DCR upload", func(t *testing.T) {
		path := "/dataCollectionRules/dcr-local-1/streams/Custom-TestStream?" + url.Values{"api-version": {"2023-01-01"}}.Encode()
		body := `[{"Time":"2026-01-01T00:00:00Z","Message":"synthetic alert"}]`
		resp, _ := call("azure-monitor-logs", http.MethodPost, path, body, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("missing bearer status=%d", resp.StatusCode)
		}
		badVersion := "/dataCollectionRules/dcr-local-1/streams/Custom-TestStream?api-version=2022-01-01"
		resp, _ = call("azure-monitor-logs", http.MethodPost, badVersion, body, map[string]string{"Authorization": "Bearer synthetic-monitor-token"})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("unsupported DCR api-version status=%d", resp.StatusCode)
		}
		resp, data := call("azure-monitor-logs", http.MethodPost, path, body, map[string]string{"Authorization": "Bearer synthetic-monitor-token"})
		if resp.StatusCode != http.StatusNoContent || len(data) != 0 {
			t.Fatalf("DCR response status=%d body=%s", resp.StatusCode, data)
		}
	})
}
