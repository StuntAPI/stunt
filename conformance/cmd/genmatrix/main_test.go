package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"stuntapi.com/stunt/internal/adapter"
	"stuntapi.com/stunt/internal/adapter/astscan"
)

func TestParseGoRecords(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a_test.go", `package conformance

func TestX(t *testing.T) {
	Record(t, "stripe-go/v86", "stripe-style", "Customer round-trip")
	Record(t,  "aws-sdk-go-v2" , "sqs-style" , "whitespace tolerated")
}
`)
	write("b_test.go", `package conformance

func TestY(t *testing.T) {
	Record(t, "twilio-go", "twilio-style", "CreateMessage")
}
`)
	got, err := parseGoRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].SDK != "stripe-go/v86" || got[2].Name != "CreateMessage" {
		t.Fatalf("got %+v", got)
	}

	write("bad_test.go", `Record(t, "sdk", "adapter", fmt.Sprintf("dyn %d", 1))
`)
	if _, err := parseGoRecords(dir); err == nil || !strings.Contains(err.Error(), "literals only") {
		t.Fatalf("non-literal Record not rejected: %v", err)
	}

	dir2 := t.TempDir()
	// gofmt preserves a line-broken argument list; the call-count guard
	// must still see it.
	write2 := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir2, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write2("wrapped_test.go", `Record(
	t, "sdk", "adapter", "wrapped call",
)
`)
	if _, err := parseGoRecords(dir2); err == nil || !strings.Contains(err.Error(), "literals only") {
		t.Fatalf("line-broken Record not rejected: %v", err)
	}
}

func TestParseNodeTests(t *testing.T) {
	dir := t.TempDir()
	body := `import { bootAdapter } from "../helpers";
describe("x", () => {
  test("full lifecycle", async () => {
    const h = await bootAdapter("stripe-style");
    // ===== Typed create/get (form encoded) =====
    // ===== Webhook registration, delivery verified by the SDK's own
    // constructEvent =====
  });
});
`
	if err := os.WriteFile(filepath.Join(dir, "stripe.test.ts"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// The other mapped suites must exist too (parseNodeTests reads all of
	// nodeSuiteSDK); give them minimal valid bodies.
	writeStub := func(adapter string) {
		t.Helper()
		for base, sdk := range nodeSuiteSDK {
			if sdk == "" {
				continue
			}
			_ = adapter
			if _, err := os.Stat(filepath.Join(dir, base)); err == nil {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, base),
				[]byte(fmt.Sprintf("bootAdapter(%q);\ntest(\"lifecycle\", async () => {});", adapter)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeStub("twilio-style")
	got, err := parseNodeTests(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2+len(nodeSuiteSDK)-1 { // 2 stripe sections + 1 per stubbed suite
		t.Fatalf("got %d checks, want %d: %+v", len(got), 2+len(nodeSuiteSDK)-1, got)
	}
	// The stripe sections follow the alphabetically-earlier stub suites.
	var stripeChecks []check
	for _, c := range got {
		if c.SDK == "stripe-node" {
			stripeChecks = append(stripeChecks, c)
		}
	}
	if len(stripeChecks) != 2 || stripeChecks[0].Adapter != "stripe-style" {
		t.Fatalf("stripe checks: %+v", stripeChecks)
	}
	if stripeChecks[1].Name != "Webhook registration, delivery verified by the SDK's own constructEvent" {
		t.Fatalf("multiline marker not collapsed: %q", stripeChecks[1].Name)
	}
}

func TestParseNodeTestsRejectsUnmappedSuiteFile(t *testing.T) {
	dir := t.TempDir()
	for base := range nodeSuiteSDK {
		if err := os.WriteFile(filepath.Join(dir, base),
			[]byte(`bootAdapter("x"); test("t", async () => {});`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "shopify.test.ts"),
		[]byte(`bootAdapter("shopify-style"); test("t", async () => {});`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := parseNodeTests(dir); err == nil || !strings.Contains(err.Error(), "no SDK label mapping") {
		t.Fatalf("unmapped suite file not rejected: %v", err)
	}
}

func TestParseNodeTestsFallbackRecordsEveryTest(t *testing.T) {
	dir := t.TempDir()
	body := `bootAdapter("twilio-style");
test("first", async () => {});
test("second", async () => {});
`
	for base := range nodeSuiteSDK {
		if err := os.WriteFile(filepath.Join(dir, base),
			[]byte(strings.Replace(body, "twilio-style", "stub-style", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := parseNodeTests(dir)
	if err != nil {
		t.Fatal(err)
	}
	perSDK := map[string]int{}
	for _, c := range got {
		perSDK[c.SDK]++
	}
	for _, sdk := range []string{"octokit", "stripe-node", "twilio-node"} {
		if perSDK[sdk] != 2 {
			t.Fatalf("sdk %s recorded %d checks, want 2 (second test() must not vanish)", sdk, perSDK[sdk])
		}
	}
}

func TestParseNodeTestsRequiresExactlyOneBoot(t *testing.T) {
	dir := t.TempDir()
	for base := range nodeSuiteSDK {
		body := `bootAdapter("x");
test("t", async () => {});`
		if base == "github.test.ts" {
			body = `bootAdapter("a"); bootAdapter("b");`
		}
		if err := os.WriteFile(filepath.Join(dir, base), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := parseNodeTests(dir); err == nil || !strings.Contains(err.Error(), "want exactly 1") {
		t.Fatalf("multi-boot not rejected: %v", err)
	}
}

func TestLoadVersions(t *testing.T) {
	conf := t.TempDir()
	if err := os.WriteFile(filepath.Join(conf, "go.mod"), []byte(`module m

go 1.25

require (
	github.com/aws/aws-sdk-go-v2 v1.43.7
	github.com/aws/aws-sdk-go-v2/config v1.32.38 // indirect
	github.com/google/go-github/v89 v89.0.0
)

replace x => y
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(conf, "node"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "node", "package.json"),
		[]byte(`{"dependencies": {"stripe": "^22.5.0", "octokit": "^5.0.5"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := loadVersions(conf)
	if err != nil {
		t.Fatal(err)
	}
	if got["github.com/aws/aws-sdk-go-v2"] != "v1.43.7" {
		t.Fatalf("go.mod pin: %+v", got)
	}
	if _, ok := got["github.com/aws/aws-sdk-go-v2/config"]; ok {
		t.Fatal("indirect require leaked into versions")
	}
	if got["github.com/google/go-github/v89"] != "v89.0.0" {
		t.Fatalf("major-suffixed module: %+v", got)
	}
	if got["stripe"] != "^22.5.0" {
		t.Fatalf("package.json floor: %+v", got)
	}
}

func TestResolveVersions(t *testing.T) {
	versions := map[string]string{
		"github.com/google/go-github/v89": "v89.0.0",
		"github.com/stripe/stripe-go/v86": "v86.3.0",
		"stripe":                          "^22.5.0",
		"@apple/app-store-server-library": "4.0.0",
	}
	checks := []check{
		{SDK: "go-github/v89", Adapter: "github-style", Name: "x"},
		{SDK: "stripe-go/v86", Adapter: "stripe-style", Name: "x"},
		{SDK: "stripe-node", Adapter: "stripe-style", Name: "x"},
		{SDK: "app-store-server-library", Adapter: "apple-appstore-server-style", Name: "x"},
	}
	got, err := resolveVersions(checks, versions)
	if err != nil {
		t.Fatal(err)
	}
	// The constraint travels beside the version, never inside it: a consumer
	// must be able to compare "22.5.0" without stripping a suffix first.
	for _, want := range []struct {
		label      string
		version    string
		constraint string
	}{
		{"go-github/v89", "v89.0.0", constraintPinned},
		{"stripe-go/v86", "v86.3.0", constraintPinned},
		{"stripe-node", "22.5.0", constraintFloor},
		{"app-store-server-library", "4.0.0", constraintPinned},
	} {
		g := got[want.label]
		if g.Version != want.version || g.Constraint != want.constraint {
			t.Fatalf("%s = %+v, want version %q constraint %q", want.label, g, want.version, want.constraint)
		}
	}
	// Display is the annotated form used in CONFORMANCE.md.
	if got["stripe-node"].Display() != "22.5.0 (floor)" {
		t.Fatalf("stripe-node Display() = %q", got["stripe-node"].Display())
	}
	if got["stripe-go/v86"].Display() != "v86.3.0" {
		t.Fatalf("stripe-go/v86 Display() = %q", got["stripe-go/v86"].Display())
	}
	// Language is derived from which manifest the label resolves through.
	if language("stripe-node") != "node" || language("stripe-go/v86") != "go" {
		t.Fatalf("language derivation wrong: %q %q", language("stripe-node"), language("stripe-go/v86"))
	}

	if _, err := resolveVersions([]check{{SDK: "mystery-sdk"}}, versions); err == nil ||
		!strings.Contains(err.Error(), "no module mapping") {
		t.Fatalf("unmapped sdk not rejected: %v", err)
	}
}

func TestLoadSidecarRejectsGapsAndStaleEntries(t *testing.T) {
	dir := t.TempDir()
	sc := "adapters:\n  stripe-style:\n    deviations:\n      - \"no X\"\n    missing:\n      - \"threads.list\"\n  ghost-style:\n    deviations: []\n    missing: []\n"
	if err := os.WriteFile(filepath.Join(dir, "matrix.yaml"), []byte(sc), 0o644); err != nil {
		t.Fatal(err)
	}
	// ghost-style is stale (matches no adapter); missing entry for a-style.
	ids := []string{"a-style", "stripe-style"}
	if _, err := loadSidecar(filepath.Join(dir, "matrix.yaml"), ids); err == nil ||
		!strings.Contains(err.Error(), "ghost-style") {
		t.Fatalf("stale entry not rejected: %v", err)
	}
	sc = "adapters:\n  stripe-style:\n    deviations: []\n    missing: []\n"
	if err := os.WriteFile(filepath.Join(dir, "matrix.yaml"), []byte(sc), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := loadSidecar(filepath.Join(dir, "matrix.yaml"), ids)
	if err == nil || !strings.Contains(err.Error(), "a-style") {
		t.Fatalf("missing adapter entry not rejected: %v", err)
	}
	// Full-coverage sidecar round-trips both lists.
	sc = "adapters:\n  a-style:\n    deviations: []\n    missing: []\n  stripe-style:\n    deviations:\n      - \"d\"\n    missing:\n      - \"m1\"\n      - \"m2\"\n"
	if err := os.WriteFile(filepath.Join(dir, "matrix.yaml"), []byte(sc), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = loadSidecar(filepath.Join(dir, "matrix.yaml"), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["stripe-style"].Missing) != 2 || got["stripe-style"].Missing[0] != "m1" {
		t.Fatalf("missing list not round-tripped: %+v", got["stripe-style"])
	}
	_ = got
}

func TestRenderSurfaceDetailBlock(t *testing.T) {
	adapters := []*adapter.Adapter{
		{
			ID:      "demo-style",
			API:     &adapter.APISpec{Name: "Demo API", Version: "v9"},
			Graphql: &adapter.GraphqlSpec{Schema: "schema.graphql"},
			Endpoints: []adapter.Endpoint{
				{Method: "GET", Route: "/v9/things"},
				{Method: "POST", Route: "/v9/things|weird"},
			},
		},
	}
	gaps := map[string]gapEntry{"demo-style": {Deviations: []string{"covered but different"}, Missing: []string{"no DELETE /v9/things"}}}
	doc, err := render(adapters, nil, map[string]sdkVersion{}, gaps, map[string]*surfaceOut{}, map[string][]astscan.EndpointTags{}, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"### demo-style",
		"**Covered** — 2 routes · GraphQL schema",
		"<details><summary>Routes</summary>",
		"| GET | `/v9/things` |",
		"| POST | `/v9/things\\|weird` |", // pipe escaped, row stays intact
		"**Missing** (1)",
		"- no DELETE /v9/things",
		"**Deviations** (1)",
		"- covered but different",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("render output missing %q", want)
		}
	}
	if strings.Contains(doc, "| 1 | `2017") {
		t.Error("unexpected cell content")
	}
}

func TestVMTiersDerivedFromPublishedNames(t *testing.T) {
	ads := []*adapter.Adapter{
		{ID: "marked-style"},
		{ID: "markerless-style"},
		{ID: "unsuited-style"},
	}
	vmBehav := map[string][]string{
		"marked-style": {"create round-trips", "delete removes it"},
	}
	got := vmTiers(ads, vmBehav)

	if !got["marked-style"] {
		t.Errorf("marked-style: want VM tier, got %v", got["marked-style"])
	}
	// A suite file exists but carries no // ===== marker, so it publishes no
	// behavior names and cannot claim VM verification. This is the case that
	// used to pass on os.Stat alone.
	if got["markerless-style"] {
		t.Errorf("markerless-style: suite exists but publishes no names, want no VM tier")
	}
	if got["unsuited-style"] {
		t.Errorf("unsuited-style: no suite at all, want no VM tier")
	}
}
