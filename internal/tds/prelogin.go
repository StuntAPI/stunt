// Adapted from fabric-emulator v0.41.1 under Apache-2.0. See NOTICE.
package tds

import (
	"encoding/binary"
	"fmt"
)

// PRELOGIN option tokens (MS-TDS 2.2.6.5).
const (
	plVersion    byte = 0x00
	plEncryption byte = 0x01
	plInstOpt    byte = 0x02
	plThreadID   byte = 0x03
	plMARS       byte = 0x04
	plTraceID    byte = 0x05
	plFedAuthReq byte = 0x06
	plNonce      byte = 0x07
	plTerminator byte = 0xFF
)

// Encryption negotiation values (the ENCRYPTION option payload).
const (
	EncryptOff    byte = 0x00 // encryption available, off by default
	EncryptOn     byte = 0x01 // encryption available, on
	EncryptNotSup byte = 0x02 // encryption not supported
	EncryptReq    byte = 0x03 // encryption required
)

// PreLogin contains the validated data needed to select the wire transport.
type PreLogin struct {
	Encryption byte
}

// ParsePreLogin validates a TDS 7.4 FedAuth client's option table. Never infer
// transport policy from an omitted option or two conflicting copies.
func ParsePreLogin(data []byte) (*PreLogin, error) {
	if len(data) == 0 || data[0] != plVersion {
		return nil, fmt.Errorf("tds: expected VERSION first")
	}
	type span struct{ start, end int }
	spans := make([]span, 0, 8)
	var options [256][]byte
	for i := 0; ; i += 5 {
		if i >= len(data) {
			return nil, fmt.Errorf("tds: missing PRELOGIN terminator")
		}
		token := data[i]
		if token == plTerminator {
			break
		}
		if i+5 > len(data) || options[token] != nil {
			return nil, fmt.Errorf("tds: incomplete or duplicate option %#x", token)
		}
		start := int(binary.BigEndian.Uint16(data[i+1:]))
		end := start + int(binary.BigEndian.Uint16(data[i+3:]))
		if end > len(data) || start == end {
			return nil, fmt.Errorf("tds: invalid option bounds")
		}
		options[token] = data[start:end]
		spans = append(spans, span{start, end})
	}
	tableEnd := len(spans)*5 + 1
	for i, field := range spans {
		if field.start < tableEnd {
			return nil, fmt.Errorf("tds: option inside table")
		}
		for _, prior := range spans[:i] {
			if field.start < prior.end && prior.start < field.end {
				return nil, fmt.Errorf("tds: overlapping options")
			}
		}
	}
	enc, fed := options[plEncryption], options[plFedAuthReq]
	if len(options[plVersion]) != 6 || len(enc) != 1 || enc[0] > EncryptReq || len(fed) != 1 || fed[0] != 1 || options[plNonce] != nil {
		return nil, fmt.Errorf("tds: expected TDS 7.4 encryption and token FedAuth")
	}
	return &PreLogin{Encryption: enc[0]}, nil
}

// preLoginOption is one option to emit in a PRELOGIN response.
type preLoginOption struct {
	token byte
	value []byte
}

// buildPreLogin serialises an ordered set of options into a PRELOGIN payload:
// a 5-byte table entry per option (token, big-endian offset, big-endian
// length), a terminator, then the concatenated data — offsets relative to the
// start of the payload.
func buildPreLogin(opts []preLoginOption) []byte {
	tableLen := len(opts)*5 + 1
	out := make([]byte, tableLen)
	dataOff := tableLen
	var payload []byte
	for i, o := range opts {
		e := i * 5
		out[e] = o.token
		binary.BigEndian.PutUint16(out[e+1:e+3], uint16(dataOff+len(payload)))
		binary.BigEndian.PutUint16(out[e+3:e+5], uint16(len(o.value)))
		payload = append(payload, o.value...)
	}
	out[len(opts)*5] = plTerminator
	return append(out, payload...)
}

// serverVersion is the version reported in the PRELOGIN VERSION option:
// SQL Server 2022 (16.0.4000). The Microsoft ODBC driver reads this and refuses
// to connect to anything it reads as SQL Server 2000-or-earlier (a 0.0.0.0
// version), so a real major version is required for pyodbc/SSMS-family clients
// (go-mssqldb does not check it). UL_VERSION is major, minor, then a big-endian
// build number; US_SUBBUILD follows.
var serverVersion = []byte{16, 0, 0x0F, 0xA0, 0, 0} // 16.0.4000, subbuild 0
