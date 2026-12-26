package adapters

import (
	"os"
	"path/filepath"
	"testing"

	"stuntapi.com/stunt/internal/adapter/runtime"
	"stuntapi.com/stunt/internal/primitives/clock"
	"stuntapi.com/stunt/internal/primitives/kv"
	"stuntapi.com/stunt/internal/starlark"
)

func TestPaddleStyleValidation(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(repoAdaptersDir(t), "paddle-style", "scripts", name+".star"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	counters, err := kv.Open(filepath.Join(t.TempDir(), "kv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer counters.Close()
	builtins := runtime.BuildAllBuiltins(runtime.BuiltinOptions{KV: counters, Clock: clock.NewClock()})
	lib := read("lib")
	invalid := func(script, handler string, body map[string]any) {
		t.Helper()
		vm, err := starlark.LoadWithLib(read(script), lib, builtins)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := vm.Call(handler, starlark.Request{Method: "POST", Headers: map[string]string{"Authorization": "Bearer pdl_sdbx_apikey_stunt"}, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Status != 400 || resp.Body["error"] == nil || resp.Headers["Request-Id"] == "" || resp.Body["meta"].(map[string]any)["request_id"] != resp.Headers["Request-Id"] {
			t.Fatalf("%s(%v) = %+v, want 400 with error and request ID", handler, body, resp)
		}
	}
	// ===== reject malformed checkout items and unsupported collection modes =====
	for _, items := range []any{nil, "item", []any{}, []any{nil}, []any{map[string]any{"quantity": 1, "price": false}}} {
		invalid("transactions", "on_create_transaction", map[string]any{"items": items})
	}
	invalid("transactions", "on_create_transaction", map[string]any{"collection_mode": "manual", "items": []any{map[string]any{}}})
	// ===== reject partial refunds and credits before reserving funds =====
	for _, body := range []map[string]any{
		{"type": "partial", "action": "refund"},
		{"type": "full", "action": "credit"},
		{"type": "full", "action": "refund", "items": []any{nil}},
	} {
		body["transaction_id"] = "txn_unknown"
		body["reason"] = "Test"
		invalid("adjustments", "on_create_adjustment", body)
	}
}
