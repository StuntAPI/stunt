package tds

import "testing"

func TestSecurityTokenFraming(t *testing.T) {
	feature := []byte{2, 7, 0, 0, 0, 3, 2, 0, 0, 0, 'a', 0}
	valid := append([]byte(nil), feature...)
	valid = append(valid, 0xff)
	if got, err := fedAuthToken(valid, 0); err != nil || got != "a" {
		t.Fatalf("expected one security token: %v", err)
	}
	for cut := 0; cut < len(valid); cut++ {
		if _, err := fedAuthToken(valid[:cut], 0); err == nil {
			t.Errorf("accepted truncation at byte %d", cut)
		}
	}
	for _, bad := range [][]byte{append(valid, 0), append(feature, valid...)} {
		if _, err := fedAuthToken(bad, 0); err == nil {
			t.Error("accepted trailing or duplicate feature")
		}
	}
	for index, value := range map[int]byte{1: 0xff, 5: 2, 6: 1, 9: 0xff} {
		bad := append([]byte(nil), valid...)
		bad[index] = value
		if _, err := fedAuthToken(bad, 0); err == nil {
			t.Errorf("accepted malformed field at %d", index)
		}
	}
}
