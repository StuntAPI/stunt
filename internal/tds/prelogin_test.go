package tds

import "testing"

func TestTransportNegotiation(t *testing.T) {
	valid := []preLoginOption{{plVersion, serverVersion}, {plEncryption, []byte{EncryptOn}}, {plFedAuthReq, []byte{1}}}
	packet := buildPreLogin(valid)
	got, err := ParsePreLogin(packet)
	if err != nil || got.Encryption != EncryptOn {
		t.Fatalf("expected encrypted FedAuth: %v", err)
	}
	for cut := 0; cut < len(packet); cut++ {
		if _, err := ParsePreLogin(packet[:cut]); err == nil {
			t.Fatalf("accepted truncation at byte %d", cut)
		}
	}
	for name, options := range map[string][]preLoginOption{
		"missing encryption":   {valid[0], valid[2]},
		"duplicate encryption": {valid[0], valid[1], valid[2], {plEncryption, []byte{EncryptNotSup}}},
		"unknown encryption":   {valid[0], {plEncryption, []byte{99}}, valid[2]},
		"oversized encryption": {valid[0], {plEncryption, []byte{1, 2}}, valid[2]},
		"missing FedAuth":      valid[:2],
		"disabled FedAuth":     {valid[0], valid[1], {plFedAuthReq, []byte{0}}},
		"nonce":                {valid[0], valid[1], valid[2], {plNonce, make([]byte, 32)}},
	} {
		if _, err := ParsePreLogin(buildPreLogin(options)); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, offset := range []byte{0, 16, 23, 255} {
		changed := append([]byte(nil), packet...)
		changed[7] = offset
		if _, err := ParsePreLogin(changed); err == nil {
			t.Errorf("accepted invalid encryption offset %d", offset)
		}
	}
}
