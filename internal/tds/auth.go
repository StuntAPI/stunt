package tds

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"
)

const entraMockPublicKey = `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAvr9/xXKqJmLa53C2IDf3
DUu83XmYEwqLbxD62LJg7x+aLJ1d1uFHDiCphI5ab6d1fEx6BKa0CVJ9VG74+Fg5
vM07SgztJgWvHpFGDM4lB5v/BCe45sfObjMkPkRCcBAvZoPmRt3OilX8pmbABpCA
jBiaT/nb6O7a85VfrYzif7iYpDWqpymZgCS6PO/o9ju/UHqwhB2EzjZdNZGiwPfn
2dEri50WCoKWtXSJEG3GhsBueCRG5jzbhIGtPP7XjnZCf79ISr2V44OahuK0LxrF
YV9d3r7sCGj0mtH5ExXUjlX9yIKqWDwHr2RuadNFzE8AjkyKyH7Xgc06y5t2/9cA
oQIDAQAB
-----END PUBLIC KEY-----`

type entraClaims struct {
	Issuer    string `json:"iss"`
	Audience  string `json:"aud"`
	Tenant    string `json:"tid"`
	Subject   string `json:"sub"`
	Client    string `json:"azp"`
	Kind      string `json:"idtyp"`
	Expires   int64  `json:"exp"`
	NotBefore int64  `json:"nbf"`
}

// VerifyEntra validates tokens minted by the local entra-id-style adapter.
// An empty client allows any local app registration; a nonempty client binds azp.
func VerifyEntra(token, tenant, client, audience string) error {
	if tenant == "" {
		tenant = "mock-tenant"
	}
	if audience == "" {
		audience = "https://database.windows.net"
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("malformed JWT")
	}
	decode := func(s string) ([]byte, error) {
		if s == "" || len(s)%4 == 1 {
			return nil, errors.New("invalid base64url")
		}
		return base64.RawURLEncoding.DecodeString(s)
	}
	hb, err := decode(parts[0])
	if err != nil {
		return errors.New("invalid JWT header")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if json.Unmarshal(hb, &header) != nil || header.Alg != "RS256" || header.Kid != "mock-entra-kid-1" {
		return errors.New("unsupported JWT signing key")
	}
	payload, err := decode(parts[1])
	if err != nil {
		return errors.New("invalid JWT payload")
	}
	var claims entraClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return errors.New("invalid JWT claims")
	}
	if claims.Issuer != "https://login.microsoftonline.com/"+tenant+"/v2.0" || claims.Tenant != tenant || claims.Audience != audience || claims.Subject == "" || claims.Client == "" || claims.Expires <= time.Now().Unix() || (claims.NotBefore != 0 && claims.NotBefore > time.Now().Unix()) {
		return errors.New("JWT issuer, audience, tenant, principal, or lifetime is invalid")
	}
	if client != "" && claims.Client != client {
		return errors.New("JWT client is not allowed")
	}
	if claims.Kind != "app" {
		return errors.New("only local app identities are accepted")
	}
	block, _ := pem.Decode([]byte(entraMockPublicKey))
	if block == nil {
		return errors.New("local Entra public key is invalid")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("parse local Entra key: %w", err)
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return errors.New("local Entra key is not RSA")
	}
	sig, err := decode(parts[2])
	if err != nil {
		return errors.New("invalid JWT signature encoding")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(rsaKey, crypto.SHA256, sum[:], sig); err != nil {
		return errors.New("JWT signature is invalid")
	}
	return nil
}
