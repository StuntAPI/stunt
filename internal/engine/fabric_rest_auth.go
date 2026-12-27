package engine

import (
	"net/http"
	"strings"

	"stuntapi.com/stunt/internal/tds"
)

// Preserve the adapter's bearer-presence mode for existing manifests. Once a
// tenant or client is configured, apply the binding before any profile rules.
func fabricRESTAuth(config map[string]any, next http.HandlerFunc) http.HandlerFunc {
	tenantValue, hasTenant := config["entra_tenant_id"]
	clientValue, hasClient := config["entra_client_id"]
	if !hasTenant && !hasClient {
		return next
	}
	tenant, tenantOK := tenantValue.(string)
	client, clientOK := clientValue.(string)
	if (hasTenant && (!tenantOK || strings.TrimSpace(tenant) == "")) || (hasClient && (!clientOK || strings.TrimSpace(client) == "")) {
		return func(w http.ResponseWriter, _ *http.Request) {
			writeStatus(w, http.StatusServiceUnavailable, `{"errorCode":"InvalidConfiguration","message":"Expected nonempty Entra identifiers."}`)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Values("Authorization")
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(auth) != 1 || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") ||
			tds.VerifyEntra(parts[1], tenant, client, "https://api.fabric.microsoft.com") != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeStatus(w, http.StatusUnauthorized, `{"errorCode":"Unauthorized","message":"Supply a local Fabric access token."}`)
			return
		}
		next(w, r)
	}
}
