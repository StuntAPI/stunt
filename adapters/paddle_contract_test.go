package adapters

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
	"stuntapi.com/stunt/internal/adapter/runtime"
	"stuntapi.com/stunt/internal/primitives/clock"
	"stuntapi.com/stunt/internal/primitives/kv"
	"stuntapi.com/stunt/internal/starlark"
)

const paddleOpenAPISpecEnv = "STUNT_PADDLE_OPENAPI_SPEC"

var (
	paddleHTTPMethods = map[string]bool{
		"get": true, "post": true, "put": true, "patch": true,
		"delete": true, "head": true, "options": true, "trace": true,
	}
	paddlePathParam = regexp.MustCompile(`\{([^{}]+)\}`)
)

type paddleEndpoint struct {
	Route   string `yaml:"route"`
	Method  string `yaml:"method"`
	Handler string `yaml:"handler"`
}

type paddleAdapterManifest struct {
	Endpoints []paddleEndpoint `yaml:"endpoints"`
}

func TestPaddleOpenAPIContract(t *testing.T) {
	routes, events := readPaddleRouteFixture(t)
	if len(routes) != 126 || len(events) != 56 {
		t.Fatalf("pinned Paddle contract has %d routes and %d webhook names, want 126 and 56", len(routes), len(events))
	}

	adapterDir := filepath.Join(repoAdaptersDir(t), "paddle-style")
	manifestBytes, err := os.ReadFile(filepath.Join(adapterDir, "adapter.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest paddleAdapterManifest
	if err := yaml.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("parse Paddle adapter manifest: %v", err)
	}
	implemented := make(map[string]paddleEndpoint, len(manifest.Endpoints))
	scriptCache := make(map[string]string)
	for _, endpoint := range manifest.Endpoints {
		key := endpointKey(endpoint.Method, endpoint.Route)
		if _, exists := implemented[key]; exists {
			t.Errorf("duplicate Paddle adapter endpoint %s", key)
		}
		implemented[key] = endpoint
		checkPaddleHandler(t, adapterDir, endpoint, scriptCache)
	}

	var missing []string
	for route := range routes {
		if _, ok := implemented[route]; !ok {
			missing = append(missing, route)
		}
	}
	if len(missing) != 0 {
		sort.Strings(missing)
		t.Errorf("Paddle adapter is missing official routes: %s", strings.Join(missing, ", "))
	}
	allowedExtras := map[string]bool{
		"GET /adjustments/{adjustment_id}":                    true,
		"POST /_stunt/transactions/{transaction_id}/complete": true,
	}
	var extras []string
	for route := range implemented {
		if routes[route] {
			continue
		}
		if !allowedExtras[route] {
			extras = append(extras, route)
		}
	}
	if len(extras) != 0 {
		sort.Strings(extras)
		t.Errorf("Paddle adapter has unexpected extra routes: %s", strings.Join(extras, ", "))
	}
	for route := range allowedExtras {
		if _, ok := implemented[route]; !ok {
			t.Errorf("Paddle adapter is missing allowed local route %s", route)
		}
	}

	testPaddleEventCatalog(t, adapterDir, events)
	if specPath := os.Getenv(paddleOpenAPISpecEnv); specPath != "" {
		upstreamRoutes, upstreamEvents, err := readPaddleOpenAPI(specPath)
		if err != nil {
			t.Fatalf("read %s: %v", paddleOpenAPISpecEnv, err)
		}
		if !sameSet(routes, upstreamRoutes) {
			t.Errorf("supplied Paddle OpenAPI route set differs from pinned route manifest: %s", setDifference(routes, upstreamRoutes))
		}
		if !sameSet(events, upstreamEvents) {
			t.Errorf("supplied Paddle OpenAPI webhook names differ from pinned manifest: %s", setDifference(events, upstreamEvents))
		}
	}
}

func endpointKey(method, route string) string {
	return strings.ToUpper(strings.TrimSpace(method)) + " " + route
}

func readPaddleRouteFixture(t *testing.T) (map[string]bool, map[string]bool) {
	t.Helper()
	path := filepath.Join(repoAdaptersDir(t), "testdata", "paddle_routes.txt")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	routes, events := map[string]bool{}, map[string]bool{}
	for lineNo, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		switch {
		case len(fields) == 3 && fields[0] == "ROUTE":
			key := endpointKey(fields[1], fields[2])
			if routes[key] {
				t.Errorf("duplicate route fixture entry on line %d: %s", lineNo+1, key)
			}
			routes[key] = true
		case len(fields) == 2 && fields[0] == "EVENT":
			if events[fields[1]] {
				t.Errorf("duplicate event fixture entry on line %d: %s", lineNo+1, fields[1])
			}
			events[fields[1]] = true
		default:
			t.Errorf("invalid Paddle contract fixture line %d", lineNo+1)
		}
	}
	return routes, events
}

func checkPaddleHandler(t *testing.T, adapterDir string, endpoint paddleEndpoint, cache map[string]string) {
	t.Helper()
	parts := strings.Split(endpoint.Handler, "#")
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "scripts/") || parts[1] == "" {
		t.Errorf("%s has invalid handler reference %q", endpointKey(endpoint.Method, endpoint.Route), endpoint.Handler)
		return
	}
	source, ok := cache[parts[0]]
	if !ok {
		data, err := os.ReadFile(filepath.Join(adapterDir, filepath.FromSlash(parts[0])))
		if err != nil {
			t.Errorf("%s handler source: %v", endpointKey(endpoint.Method, endpoint.Route), err)
			return
		}
		source = string(data)
		cache[parts[0]] = source
	}
	if parts[0] != "scripts/lib.star" {
		lib, ok := cache["scripts/lib.star"]
		if !ok {
			data, err := os.ReadFile(filepath.Join(adapterDir, "scripts", "lib.star"))
			if err != nil {
				t.Errorf("Paddle shared library: %v", err)
				return
			}
			lib = string(data)
			cache["scripts/lib.star"] = lib
		}
		source += "\n" + lib
	}
	if !paddleHasHandler(source, parts[1]) {
		t.Errorf("%s handler %s is not defined", endpointKey(endpoint.Method, endpoint.Route), endpoint.Handler)
		return
	}
	for _, param := range paddlePathParam.FindAllStringSubmatch(endpoint.Route, -1) {
		quoted := `"` + param[1] + `"`
		if !strings.Contains(source, quoted) && !strings.Contains(source, `'`+param[1]+`'`) {
			t.Errorf("%s handler %s does not read path parameter %q", endpointKey(endpoint.Method, endpoint.Route), endpoint.Handler, param[1])
		}
	}
}

func paddleHasHandler(source, name string) bool {
	return strings.Contains("\n"+source, "\ndef "+name+"(")
}

func testPaddleEventCatalog(t *testing.T, adapterDir string, want map[string]bool) {
	t.Helper()
	kvStore, err := kv.Open(filepath.Join(t.TempDir(), "paddle-contract-kv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer kvStore.Close()
	builtins := runtime.BuildAllBuiltins(runtime.BuiltinOptions{KV: kvStore, Clock: clock.NewClock()})
	events, err := os.ReadFile(filepath.Join(adapterDir, "scripts", "events.star"))
	if err != nil {
		t.Fatal(err)
	}
	lib, err := os.ReadFile(filepath.Join(adapterDir, "scripts", "lib.star"))
	if err != nil {
		t.Fatal(err)
	}
	vm, err := starlark.LoadWithLib(string(events), string(lib), builtins)
	if err != nil {
		t.Fatalf("load Paddle event handlers: %v", err)
	}
	response, err := vm.Call("on_list_event_types", starlark.Request{Method: "GET", Path: "/event-types", Headers: map[string]string{"Authorization": "Bearer pdl_sdbx_apikey_contract"}})
	if err != nil {
		t.Fatalf("call Paddle event catalog: %v", err)
	}
	if response.Status != 200 {
		t.Fatalf("Paddle event catalog returned %d, want 200", response.Status)
	}
	rows, ok := response.Body["data"].([]any)
	if !ok {
		t.Fatalf("Paddle event catalog data has type %T", response.Body["data"])
	}
	got := make(map[string]bool, len(rows))
	for i, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("Paddle event catalog item %d has type %T", i, item)
		}
		name, ok := row["name"].(string)
		if !ok || name == "" {
			t.Fatalf("Paddle event catalog item %d has no name", i)
		}
		got[name] = true
	}
	if !sameSet(want, got) {
		t.Errorf("Paddle event catalog differs from pinned webhook names: %s", setDifference(want, got))
	}
}

func readPaddleOpenAPI(path string) (map[string]bool, map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var document any
	if json.Unmarshal(data, &document) != nil {
		if err := yaml.Unmarshal(data, &document); err != nil {
			return nil, nil, fmt.Errorf("decode JSON or YAML OpenAPI: %w", err)
		}
	}
	root, ok := document.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("OpenAPI document must be an object")
	}
	paths, ok := root["paths"].(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("OpenAPI paths must be an object")
	}
	routes := make(map[string]bool)
	for path, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("path item %q must be an object", path)
		}
		for method := range item {
			if paddleHTTPMethods[strings.ToLower(method)] {
				routes[endpointKey(method, path)] = true
			}
		}
	}
	webhooks, ok := root["webhooks"].(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("OpenAPI webhooks must be an object")
	}
	events := make(map[string]bool, len(webhooks))
	for name := range webhooks {
		events[name] = true
	}
	return routes, events, nil
}

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for key := range a {
		if !b[key] {
			return false
		}
	}
	return true
}

func setDifference(expected, actual map[string]bool) string {
	var missing, extra []string
	for item := range expected {
		if !actual[item] {
			missing = append(missing, item)
		}
	}
	for item := range actual {
		if !expected[item] {
			extra = append(extra, item)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return fmt.Sprintf("missing=%v extra=%v", missing, extra)
}
