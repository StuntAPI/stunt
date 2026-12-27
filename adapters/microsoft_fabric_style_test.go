package adapters_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"stuntapi.com/stunt/internal/engine"
	"stuntapi.com/stunt/internal/manifest"
)

type fabricResponse struct {
	ID, WorkspaceID, DisplayName, Description, Type, ConnectionString          string
	ErrorCode, RequestID, Message, Status, CreationMode, ConnectionMode, State string
	ContinuationToken, ContinuationURI                                         string
	PercentComplete, RetentionDays                                             int
	Properties                                                                 struct {
		ConnectionString, CollationType, CreatedDate, LastUpdatedTime string
		ParentWarehouseID, SnapshotDateTime                           string
	}
	Definition struct {
		Format string
		Parts  []struct{ Path, Payload, PayloadType string }
	}
	Value                 []fabricResponse
	CustomSQLPoolsEnabled bool
	CustomSQLPools        []struct{ Name string }
	AuditActionsAndGroups []string
	headers               http.Header
}

// Exercise the manifest's actual routing, including literal settings routes
// that would otherwise be captured by the warehouse ID parameter.
func fabricClient(t *testing.T, profile string) (string, func(string, string, string, int) fabricResponse) {
	t.Helper()
	dir, err := filepath.Abs("microsoft-fabric-style")
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(&manifest.Manifest{Path: filepath.Join(t.TempDir(), "stunt.yaml"), Version: 1, Network: manifest.Network{Mode: "port"}, Services: map[string]manifest.Service{"fabric": {Adapter: dir}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	if profile != "" {
		if err := e.SetServiceProfile("fabric", profile); err != nil {
			t.Fatal(err)
		}
	}
	addrs, cancel, err := e.ServeForTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	base := addrs["fabric"]
	return base, func(method, path, body string, want int) fabricResponse {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if want != 401 {
			req.Header.Set("Authorization", "Bearer synthetic-local")
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("%s %s got %d, want %d: %s", method, path, resp.StatusCode, want, data)
		}
		var out fabricResponse
		if len(data) > 0 {
			if err := json.Unmarshal(data, &out); err != nil {
				t.Fatalf("%s %s: %v: %s", method, path, err, data)
			}
		}
		if want >= 400 && (out.ErrorCode == "" || out.RequestID == "" || out.Message == "") {
			t.Fatalf("%s %s missing Fabric error fields: %s", method, path, data)
		}
		out.headers = resp.Header
		return out
	}
}

const fabricWorkspace = "/v1/workspaces/00000000-0000-4000-8000-000000000001"
const fabricWarehouses = fabricWorkspace + "/warehouses"

func TestFabricWarehouse(t *testing.T) {
	base, call := fabricClient(t, "")
	// ===== Bearer gate, workspace discovery and unknown workspace =====
	call("GET", "/v1/workspaces", "", 401)
	ws := call("GET", "/v1/workspaces", "", 200).Value
	if len(ws) != 1 || "/v1/workspaces/"+ws[0].ID != fabricWorkspace || ws[0].Type != "Workspace" {
		t.Fatalf("workspaces: %+v", ws)
	}
	if got := call("GET", fabricWorkspace, "", 200); got.ID != ws[0].ID || got.DisplayName == "" {
		t.Fatalf("workspace: %+v", got)
	}
	call("GET", "/v1/workspaces/missing/warehouses", "", 404)
	// ===== Warehouse create, read, rename, connection string and delete =====
	path := fabricWarehouses
	for _, body := range []string{"[]", "{}", `{"displayName":" "}`, `{"displayName":"Bad","creationPayload":{"collationType":"wrong"}}`, `{"displayName":"Bad","definition":{},"creationPayload":{}}`} {
		call("POST", path, body, 400)
	}
	item := call("POST", path, `{"displayName":"Sales","description":"Original","creationPayload":{"collationType":"Latin1_General_100_CI_AS_KS_WS_SC_UTF8"}}`, 201)
	if item.ID == "" || item.Type != "Warehouse" || item.WorkspaceID != ws[0].ID {
		t.Fatalf("created: %+v", item)
	}
	id := path + "/" + item.ID
	p := call("GET", id, "", 200).Properties
	if p.CollationType != "Latin1_General_100_CI_AS_KS_WS_SC_UTF8" || p.CreatedDate == "" || p.LastUpdatedTime == "" || !strings.Contains(p.ConnectionString, "Database="+item.ID+";") || !strings.Contains(p.ConnectionString, "Encrypt=Mandatory;") {
		t.Fatalf("properties: %+v", p)
	}
	if c := call("GET", id+"/connectionString", "", 200); c.ConnectionString != p.ConnectionString {
		t.Fatalf("unexpected connection string: %s", c.ConnectionString)
	}
	call("GET", id+"/connectionString?transport=plaintext", "", 400)
	if c := call("GET", id+"/connectionString?privateLinkType=Workspace", "", 200); c.ConnectionString != "private.local.datawarehouse.fabric.invalid" {
		t.Fatal("expected metadata-only private endpoint")
	}
	if c := call("POST", path, `{"displayName":"sales"}`, 409); c.ErrorCode != "ItemDisplayNameAlreadyInUse" {
		t.Fatal(c.ErrorCode)
	}
	call("PATCH", id, `{"displayName":"Orders"}`, 200)
	if got := call("GET", id, "", 200); got.DisplayName != "Orders" || got.Description != "Original" {
		t.Fatalf("update: %+v", got)
	}
	// ===== Warehouse folder filters and continuation links =====
	for _, name := range []string{"East", "West"} {
		call("POST", path, fmt.Sprintf(`{"displayName":%q,"folderId":"00000000-0000-4000-8000-000000000002"}`, name), 201)
	}
	page := call("GET", path, "", 200)
	if len(page.Value) != 2 || page.ContinuationToken == "" || page.ContinuationURI != base+path+"?continuationToken="+page.ContinuationToken {
		t.Fatalf("first page: %+v", page)
	}
	last := call("GET", strings.TrimPrefix(page.ContinuationURI, base), "", 200)
	if len(last.Value) != 1 || last.ContinuationURI != "" || last.Value[0].ID == page.Value[0].ID || last.Value[0].ID == page.Value[1].ID {
		t.Fatalf("last page: %+v", last)
	}
	if root := call("GET", path+"?recursive=false", "", 200); len(root.Value) != 1 || root.Value[0].ID != item.ID {
		t.Fatalf("root: %+v", root)
	}
	call("GET", path+"?continuationToken=invalid", "", 400)
	call("DELETE", id, "", 200)
	call("GET", id, "", 404)
	call("DELETE", id, "", 404)
}

func TestFabricSnapshot(t *testing.T) {
	// ===== Snapshot parent validation, point-in-time update and deletion =====
	_, call := fabricClient(t, "")
	snapshots := fabricWorkspace + "/warehouseSnapshots"
	parent := call("POST", fabricWarehouses, `{"displayName":"Data"}`, 201)
	call("POST", snapshots, `{"displayName":"Missing","creationPayload":{"parentWarehouseId":"missing"}}`, 404)
	snap := call("POST", snapshots, fmt.Sprintf(`{"displayName":"Copy","creationPayload":{"parentWarehouseId":%q,"snapshotDateTime":"2025-01-02T03:04:05Z"}}`, parent.ID), 201)
	if snap.Type != "WarehouseSnapshot" || snap.Properties.ParentWarehouseID != parent.ID || snap.Properties.SnapshotDateTime != "2025-01-02T03:04:05Z" {
		t.Fatalf("snapshot: %+v", snap)
	}
	path := snapshots + "/" + snap.ID
	call("GET", fabricWarehouses+"/"+snap.ID, "", 404)
	call("DELETE", fabricWarehouses+"/"+parent.ID, "", 409)
	call("PATCH", path, `{"displayName":"Current","properties":{"snapshotDateTime":"2025-02-02T03:04:05Z"}}`, 200)
	if item := call("GET", path, "", 200); item.DisplayName != "Current" || item.Properties.SnapshotDateTime != "2025-02-02T03:04:05Z" {
		t.Fatalf("snapshot read: %+v", item)
	}
	if all := call("GET", snapshots, "", 200); len(all.Value) != 1 || all.Value[0].ID != snap.ID {
		t.Fatalf("snapshots: %+v", all)
	}
	call("DELETE", path+"?hardDelete=true", "", 200)
	call("GET", path, "", 404)
	call("DELETE", fabricWarehouses+"/"+parent.ID, "", 200)
}

func TestFabricOperations(t *testing.T) {
	// ===== Asynchronous creation, polling, result retries and unknown operations =====
	base, call := fabricClient(t, "async")
	call("GET", "/v1/operations/missing", "", 404)
	start := call("POST", fabricWarehouses, `{"displayName":"Async"}`, 202)
	opID := start.headers.Get("x-ms-operation-id")
	op := "/v1/operations/" + opID
	if opID == "" || start.headers.Get("Location") != base+op || start.headers.Get("Retry-After") == "" {
		t.Fatalf("accepted: %v", start.headers)
	}
	call("GET", op+"/result", "", 409)
	running := call("GET", op, "", 200)
	if running.Status != "Running" || running.PercentComplete >= 100 || running.headers.Get("Location") != base+op || running.headers.Get("Retry-After") == "" {
		t.Fatalf("running: %+v", running)
	}
	for range 2 {
		done := call("GET", op, "", 200)
		if done.Status != "Succeeded" || done.PercentComplete != 100 || done.headers.Get("Location") != base+op+"/result" || done.headers.Get("Retry-After") != "" {
			t.Fatalf("done: %+v", done)
		}
	}
	result := call("GET", op+"/result", "", 200)
	if result.DisplayName != "Async" || result.ID == "" {
		t.Fatalf("result: %+v", result)
	}
	call("PATCH", fabricWarehouses+"/"+result.ID, `{"displayName":"Changed"}`, 200)
	if again := call("GET", op+"/result", "", 200); again.ID != result.ID || again.DisplayName != "Async" {
		t.Fatalf("replayed result: %+v", again)
	}
}

func TestFabricRestore(t *testing.T) {
	_, call := fabricClient(t, "")
	// ===== Warehouse definitions preserve inline parts and reject malformed replacements =====
	const original = `{"format":"sqlproj","parts":[{"path":"local.sqlproj","payload":"PGEvPg==","payloadType":"InlineBase64"}]}`
	item := call("POST", fabricWarehouses, `{"displayName":"History","definition":`+original+`}`, 201)
	path := fabricWarehouses + "/" + item.ID
	verify := func(format, payload string) {
		t.Helper()
		d := call("POST", path+"/getDefinition?format="+format, "", 200).Definition
		if d.Format != format || len(d.Parts) != 1 || d.Parts[0].Payload != payload || d.Parts[0].PayloadType != "InlineBase64" {
			t.Fatalf("definition: %+v", d)
		}
	}
	call("POST", path+"/updateDefinition", `{"definition":{"parts":[{"path":"broken","payloadType":"InlineBase64","payload":"?"}]}}`, 400)
	verify("sqlproj", "PGEvPg==")
	// ===== Restore points are scoped to a warehouse and restore its saved definition =====
	points := path + "/restorePoints"
	point := call("POST", points, `{"displayName":"Before"}`, 201)
	if point.ID == "" || point.CreationMode != "UserDefined" {
		t.Fatalf("restore point: %+v", point)
	}
	rp := points + "/" + point.ID
	call("PATCH", rp, `{"description":"Checkpoint"}`, 200)
	if got := call("GET", rp, "", 200); got.DisplayName != "Before" || got.Description != "Checkpoint" {
		t.Fatalf("updated restore point: %+v", got)
	}
	if list := call("GET", points, "", 200); len(list.Value) != 1 || list.Value[0].ID != point.ID {
		t.Fatalf("restore points: %+v", list)
	}
	other := call("POST", fabricWarehouses, `{"displayName":"Other"}`, 201)
	call("GET", fabricWarehouses+"/"+other.ID+"/restorePoints/"+point.ID, "", 404)
	call("POST", path+"/updateDefinition", `{"definition":{"format":"dacpac","parts":[{"path":"definition.dacpac","payloadType":"InlineBase64","payload":"c3R1bnQ="}]}}`, 200)
	verify("dacpac", "c3R1bnQ=")
	call("POST", rp+"/restore", "", 200)
	verify("sqlproj", "PGEvPg==")
	call("DELETE", rp, "", 200)
	call("GET", rp, "", 404)
}

func TestFabricSettings(t *testing.T) {
	_, call := fabricClient(t, "")
	// ===== Workspace connection mode and custom SQL pool allocation =====
	mode := fabricWarehouses + "/settings"
	call("POST", mode+"/setConnectionMode", `{"connectionMode":"Bad"}`, 400)
	call("POST", mode+"/setConnectionMode", `{"connectionMode":"Proxy"}`, 200)
	if got := call("GET", mode, "", 200); got.ConnectionMode != "Proxy" {
		t.Fatalf("settings: %+v", got)
	}
	pools := fabricWarehouses + "/sqlPoolsConfiguration"
	call("PATCH", pools, `{"customSQLPoolsEnabled":true,"customSQLPools":[{"name":"ETL","maxResourcePercentage":60},{"name":"BI","maxResourcePercentage":60}]}`, 400)
	call("PATCH", pools, `{"customSQLPoolsEnabled":true,"customSQLPools":[{"name":"ETL","isDefault":true,"maxResourcePercentage":100}]}`, 200)
	if got := call("GET", pools, "", 200); !got.CustomSQLPoolsEnabled || len(got.CustomSQLPools) != 1 || got.CustomSQLPools[0].Name != "ETL" {
		t.Fatalf("pools: %+v", got)
	}
	// ===== Per-warehouse SQL audit settings and action groups =====
	id := call("POST", fabricWarehouses, `{"displayName":"Audit"}`, 201).ID
	audit := fabricWarehouses + "/" + id + "/settings/sqlAudit"
	call("PATCH", audit, `{"state":"Unknown"}`, 400)
	call("PATCH", audit, `{"state":"Enabled","retentionDays":7}`, 200)
	call("POST", audit+"/setAuditActionsAndGroups", `["BATCH_COMPLETED_GROUP"]`, 200)
	if got := call("GET", audit, "", 200); got.State != "Enabled" || got.RetentionDays != 7 || len(got.AuditActionsAndGroups) != 1 || got.AuditActionsAndGroups[0] != "BATCH_COMPLETED_GROUP" {
		t.Fatalf("audit: %+v", got)
	}
}
