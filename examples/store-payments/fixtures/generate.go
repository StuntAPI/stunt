// Package fixtures generates synthetic store responses and disposable credentials.
package fixtures

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

type object = map[string]any

const app = "test.example.store"
const issuer = "publisher@example.test"
const scope = "https://www.googleapis.com/auth/androidpublisher"

type fixtures struct {
	dir, owner string
	now        time.Time
	err        error
}

func (f *fixtures) write(name string, data []byte) {
	if f.err == nil {
		f.err = os.WriteFile(filepath.Join(f.dir, name), data, 0600)
	}
}

func encode(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func (f *fixtures) save(name string, value any) { f.write(name+".json", encode(value)) }

func ecKey() *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return k
}

func rsaKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

func (f *fixtures) client(name string, key crypto.Signer) string {
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}
	f.write(name+".pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}))
	public, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}))
}

func signed(key crypto.Signer, header, claims object) string {
	b64 := base64.RawURLEncoding.EncodeToString
	input := b64(encode(header)) + "." + b64(encode(claims))
	hash := sha256.Sum256([]byte(input))
	var signature []byte
	switch k := key.(type) {
	case *ecdsa.PrivateKey:
		r, s, err := ecdsa.Sign(rand.Reader, k, hash[:])
		if err != nil {
			panic(err)
		}
		signature = make([]byte, 64)
		r.FillBytes(signature[:32])
		s.FillBytes(signature[32:])
	case *rsa.PrivateKey:
		sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, hash[:])
		if err != nil {
			panic(err)
		}
		signature = sig
	default:
		panic("unsupported fixture key")
	}
	return input + "." + b64(signature)
}

// Simulate the certificate profile checked by offline StoreKit verifiers.
func (f *fixtures) appleSigner() (func(object) string, object) {
	var parent *x509.Certificate
	var signer *ecdsa.PrivateKey
	var chain [3]string
	for i, name := range []string{"Local store test root", "Local store test intermediate", "Local store test signer"} {
		key := ecKey()
		cert := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 1)), Subject: pkix.Name{CommonName: name}, NotBefore: f.now.AddDate(-1, 0, 0), NotAfter: f.now.AddDate(1, 0, 0), BasicConstraintsValid: true, IsCA: i < 2, KeyUsage: x509.KeyUsageDigitalSignature}
		if cert.IsCA {
			cert.KeyUsage |= x509.KeyUsageCertSign
		}
		if i == 0 {
			parent = cert
			signer = key
		} else {
			oid := asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 2, 1}
			if i == 2 {
				oid = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 11, 1}
			}
			cert.ExtraExtensions = []pkix.Extension{{Id: oid, Value: asn1.NullBytes}}
		}
		der, err := x509.CreateCertificate(rand.Reader, cert, parent, &key.PublicKey, signer)
		if err != nil {
			panic(err)
		}
		if i == 0 {
			f.write("apple-root.der", der)
		}
		chain[2-i] = base64.StdEncoding.EncodeToString(der)
		parent, signer = cert, key
	}
	// Only the opt-in mutable sandbox snapshot needs a leaf key. The root
	// and intermediate private keys never leave this function.
	der, err := x509.MarshalPKCS8PrivateKey(signer)
	if err != nil {
		panic(err)
	}
	header := object{"alg": "ES256", "x5c": chain}
	return func(body object) string { return signed(signer, header, body) }, object{"header": header, "leaf": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))}
}

// Generate writes the scenarios to an existing private directory.
func Generate(dir, owner string, now time.Time) error {
	if ok, _ := regexp.MatchString(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`, owner); !ok || owner == "00000000-0000-0000-0000-000000000000" {
		return errors.New("account must be a nonzero synthetic UUID")
	}
	f := fixtures{dir: dir, owner: owner, now: now.UTC().Truncate(time.Second)}
	f.apple()
	f.play()
	return f.err
}
