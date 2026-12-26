package starlark

import "testing"

func TestCBORWireDocuments(t *testing.T) {
	vm, err := Load(`
def post(req):
    doc = cbor.decode(req.raw_body)
    if doc == None:
        return respond(400)
    return respond(200, cbor.encode(doc, epoch_fields=["t"]))
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw    string
		status int
		want   string
	}{
		// Nested map inside a list. Timestamp 123 must retain CBOR tag 1.
		{"\xa1ax\x81\xa1at\x18\x7b", 200, "\xa1ax\x81\xa1at\xc1\x18\x7b"},
		{"\xa2ax\x01ax\x02", 400, ""}, // duplicate field
		{"\xa1ax", 400, ""},           // truncated input
		{"\xa0\xa0", 400, ""},         // two documents
	} {
		got, err := vm.Call("post", Request{RawBody: tc.raw})
		if err != nil || got.Status != tc.status || got.RawBody != tc.want {
			t.Fatalf("wire %x: status %d, body %x, err %v", tc.raw, got.Status, got.RawBody, err)
		}
	}
}
