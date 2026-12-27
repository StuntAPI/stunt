package engine

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stuntapi.com/stunt/internal/manifest"
	"stuntapi.com/stunt/internal/primitives/clock"
)

const (
	entraTenant    = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	entraAuthority = "https://login.microsoftonline.com/" + entraTenant
	entraClient    = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
)

func TestEntraIDTenantOIDC(t *testing.T) {
	vc := clock.NewVirtualClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	dir, err := filepath.Abs("../../adapters/entra-id-style")
	if err != nil {
		t.Fatal(err)
	}
	engine, err := New(&manifest.Manifest{
		Path: filepath.Join(t.TempDir(), "stunt.yaml"), Version: 1, Network: manifest.Network{Mode: "port"},
		Services: map[string]manifest.Service{"entra": {Adapter: dir}},
	}, WithClock(vc))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { engine.Close() })
	addrs, cancel, err := engine.ServeForTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	base := addrs["entra"]
	tenant := base + "/" + entraTenant
	raw, status := entraGetAuth(t, tenant+"/v2.0/.well-known/openid-configuration", "")
	var metadata map[string]any
	if status != 200 || json.Unmarshal([]byte(raw), &metadata) != nil {
		t.Fatalf("discovery = %d: %s", status, raw)
	}
	for key, path := range map[string]string{"issuer": "/v2.0", "token_endpoint": "/oauth2/v2.0/token", "authorization_endpoint": "/oauth2/v2.0/authorize", "jwks_uri": "/discovery/v2.0/keys"} {
		if metadata[key] != entraAuthority+path {
			t.Errorf("%s = %v, want %s", key, metadata[key], entraAuthority+path)
		}
	}

	verifier := strings.Repeat("synthetic-verifier", 3)
	digest := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id": {entraClient}, "redirect_uri": {"https://app.example.test/callback?ok=yes"},
		"scope": {"openid profile offline_access"}, "response_type": {"code"}, "response_mode": {"query"},
		"state": {"state&next=✓#"}, "nonce": {"nonce-01"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])},
	}
	authorize := func() string {
		t.Helper()
		resp := entraGetNoRedirect(t, tenant+"/oauth2/v2.0/authorize?"+q.Encode())
		defer resp.Body.Close()
		location := resp.Header.Get("Location")
		code := entraExtractParam(location, "code")
		if resp.StatusCode != 302 || code == "" || entraExtractParam(location, "state") != q.Get("state") || entraExtractParam(location, "ok") != "yes" {
			t.Fatalf("authorize = %d, Location %q", resp.StatusCode, location)
		}
		return code
	}
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {entraClient}, "client_secret": {"mock-secret"}, "code": {authorize()}, "redirect_uri": {q.Get("redirect_uri")}, "code_verifier": {verifier}}
	endpoint := tenant + "/oauth2/v2.0/token"
	other := base + "/other/oauth2/v2.0/token"
	entraGrantError(t, other, form, "invalid_grant")
	form.Set("code_verifier", "wrong")
	entraGrantError(t, endpoint, form, "invalid_grant")
	form.Set("code_verifier", verifier)
	tokens := entraTenantGrant(t, endpoint, form)
	entraGrantError(t, endpoint, form, "invalid_grant")
	claims := entraVerifiedClaims(t, tenant, tokens["id_token"], vc.Now())
	if claims["aud"] != entraClient || claims["nonce"] != q.Get("nonce") || claims["oid"] != "00000000-0000-0000-0000-000000000001" || claims["sub"] == "" || claims["sub"] == nil {
		t.Fatalf("unexpected identity: %v", claims)
	}
	access, _ := tokens["access_token"].(string)
	if _, status := entraGetAuth(t, base+"/v1.0/me", access); status != 200 {
		t.Fatalf("delegated /me = %d", status)
	}

	// The common directory may already contain users from earlier sign-ins.
	commonAuth := entraGetNoRedirect(t, base+"/common/oauth2/v2.0/authorize?"+q.Encode())
	commonAuth.Body.Close()
	form.Set("code", entraExtractParam(commonAuth.Header.Get("Location"), "code"))
	common := entraTenantGrant(t, base+"/common/oauth2/v2.0/token", form)
	commonAccess, _ := common["access_token"].(string)
	raw, status = entraGetAuth(t, base+"/v1.0/me", commonAccess)
	var commonUser struct{ ID string }
	if status != 200 || json.Unmarshal([]byte(raw), &commonUser) != nil || commonUser.ID == "" {
		t.Fatalf("common profile = %d: %s", status, raw)
	}
	if _, status := entraGetAuth(t, base+"/v1.0/users/"+commonUser.ID, access); status != 404 {
		t.Errorf("cross-tenant user lookup = %d, want 404", status)
	}
	raw, status = entraGetAuth(t, base+"/v1.0/users", access)
	var users struct{ Value []struct{ ID string } }
	if status != 200 || json.Unmarshal([]byte(raw), &users) != nil || len(users.Value) != 1 || users.Value[0].ID != claims["oid"] {
		t.Fatalf("tenant directory = %d: %s", status, raw)
	}

	refresh, _ := tokens["refresh_token"].(string)
	refreshForm := url.Values{"client_id": {entraClient}, "client_secret": {"mock-secret"}, "grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	entraGrantError(t, other, refreshForm, "invalid_grant")
	refreshForm.Set("client_id", "other-client")
	entraGrantError(t, endpoint, refreshForm, "invalid_grant")
	refreshForm.Set("client_id", entraClient)
	renewed := entraTenantGrant(t, endpoint, refreshForm)
	if entraVerifiedClaims(t, tenant, renewed["id_token"], vc.Now())["oid"] != claims["oid"] {
		t.Fatal("identity changed on refresh")
	}
	q.Set("scope", "openid profile")
	form.Set("code", authorize())
	online := entraTenantGrant(t, endpoint, form)
	if _, exists := online["refresh_token"]; exists {
		t.Fatal("refresh_token must be omitted without offline_access")
	}
	if entraVerifiedClaims(t, tenant, online["id_token"], vc.Now())["oid"] != claims["oid"] {
		t.Fatal("identity changed on repeat sign-in")
	}
	form.Set("code", authorize())
	vc.Advance(time.Minute)
	entraGrantError(t, endpoint, form, "invalid_grant")
	vc.Advance(3539 * time.Second)
	if _, status := entraGetAuth(t, base+"/v1.0/me", access); status != 401 {
		t.Fatalf("expired /me = %d", status)
	}
}

func entraGrantError(t *testing.T, endpoint string, form url.Values, want string) {
	t.Helper()
	body, status := entraPostForm(t, endpoint, form)
	var result struct{ Error string }
	if status != 400 || json.Unmarshal([]byte(body), &result) != nil || result.Error != want {
		t.Fatalf("grant error = %d %q, want 400 %q", status, result.Error, want)
	}
}

func entraTenantGrant(t *testing.T, endpoint string, form url.Values) map[string]any {
	t.Helper()
	raw, status := entraPostForm(t, endpoint, form)
	var result map[string]any
	if status != 200 || json.Unmarshal([]byte(raw), &result) != nil || result["token_type"] != "Bearer" || result["expires_in"] != float64(3599) {
		t.Fatalf("unexpected token response: %d, type %v, expires_in %v, error %v", status, result["token_type"], result["expires_in"], result["error"])
	}
	return result
}

func TestEntraIDTenantClientCredentials(t *testing.T) {
	base := socialAdapter(t, "entra-id-style")
	tenant := base + "/" + entraTenant
	endpoint := tenant + "/oauth2/v2.0/token"
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {entraClient}, "client_secret": {"mock-secret"}}
	for _, aud := range []string{"https://database.windows.net", "https://api.fabric.microsoft.com"} {
		form.Set("scope", aud+"/.default")
		tokens := entraTenantGrant(t, endpoint, form)
		if tokens["refresh_token"] != nil || tokens["id_token"] != nil {
			t.Fatal("app-only grant returned user tokens")
		}
		claims := entraVerifiedClaims(t, tenant, tokens["access_token"], time.Time{})
		if claims["aud"] != aud || claims["azp"] != entraClient || claims["scp"] != nil {
			t.Fatalf("unexpected app claims: %v", claims)
		}
		access, _ := tokens["access_token"].(string)
		if _, status := entraGetAuth(t, base+"/v1.0/me", access); status != 401 {
			t.Fatalf("app-only /me = %d", status)
		}
	}
	entraGrantError(t, base+"/common/oauth2/v2.0/token", form, "unsupported_grant_type")
	form.Set("scope", "https://database.windows.net/.default https://api.fabric.microsoft.com/.default")
	entraGrantError(t, endpoint, form, "invalid_scope")
	form.Set("scope", "https://api.fabric.microsoft.com/.default")
	form.Del("client_secret")
	entraGrantError(t, endpoint, form, "invalid_client")
}

func entraVerifiedClaims(t *testing.T, tenant string, token any, now time.Time) map[string]any {
	t.Helper()
	raw, status := entraGetAuth(t, tenant+"/discovery/v2.0/keys", "")
	var keys struct {
		Keys []struct{ Kid, Alg, N, E string }
	}
	if status != 200 || json.Unmarshal([]byte(raw), &keys) != nil || len(keys.Keys) != 1 {
		t.Fatalf("JWKS = %d %s", status, raw)
	}
	key := keys.Keys[0]
	decode := func(part string) []byte {
		t.Helper()
		b, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	encoded, _ := token.(string)
	parts := strings.Split(encoded, ".")
	var header struct{ Alg, Kid string }
	if len(parts) != 3 || json.Unmarshal(decode(parts[0]), &header) != nil || header.Alg != "RS256" || header.Alg != key.Alg || header.Kid == "" || header.Kid != key.Kid {
		t.Fatal("unexpected JWT header or key")
	}
	pub := rsa.PublicKey{N: new(big.Int).SetBytes(decode(key.N)), E: int(new(big.Int).SetBytes(decode(key.E)).Int64())}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&pub, crypto.SHA256, digest[:], decode(parts[2])); err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(decode(parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	iat, ok := claims["iat"].(float64)
	if !ok || (!now.IsZero() && iat != float64(now.Unix())) || claims["exp"] != iat+3599 || claims["tid"] != entraTenant || claims["iss"] != entraAuthority+"/v2.0" {
		t.Fatalf("unexpected tenant or lifetime: %v", claims)
	}
	return claims
}
