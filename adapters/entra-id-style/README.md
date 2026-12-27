# entra-id-style

A stunt adapter simulating the **Microsoft Entra ID (Azure AD)** API via Microsoft Graph, for local testing.

## Simulated API

- **Name:** Microsoft Graph / Entra ID
- **Version:** `v1.0`

## Endpoints

### OAuth2 (Microsoft identity platform v2.0)

| Method | Route | Description |
|--------|-------|-------------|
| GET | `/common/oauth2/v2.0/authorize` | Authorization code redirect (302) with `code` + `state` + `session_state`. Supports `prompt=admin_consent`. |
| POST | `/common/oauth2/v2.0/token` | Token exchange: `authorization_code` and `refresh_token` grants. Returns `{token_type, expires_in, ext_expires_in, access_token, refresh_token, scope}`. The `access_token` is a real RS256-signed JWT (verifiable against the JWKS below); `refresh_token` is only issued when the `offline_access` scope was requested. |
| GET | `/common/discovery/v2.0/keys` | JWKS: the RSA public key (as `{keys: [...]}` with `kid`, `alg: RS256`, `use: sig`) matching the fixed mock signing key, so a server-side token-verification flow runs end-to-end. |

### Tenant-specific OAuth2 and OpenID Connect

Use a synthetic tenant ID in place of `{tenant}`. Discovery advertises the Microsoft authority so issuer checks work with existing clients. Route **all** requests to `login.microsoftonline.com` through your local test transport, including signing-key requests. Use only synthetic credentials. The adapter checks for a nonempty client ID and secret and has no app registration or consent checks.

| Method | Route | Description |
|--------|-------|-------------|
| GET | `/{tenant}/v2.0/.well-known/openid-configuration` | Returns the issuer, endpoint URLs and supported flows. |
| GET | `/{tenant}/oauth2/v2.0/authorize` | Redirects with a single-use code and the caller’s state. Supports query responses and S256 PKCE. |
| POST | `/{tenant}/oauth2/v2.0/token` | Accepts form-encoded `authorization_code`, `refresh_token` and `client_credentials` grants. |
| GET | `/{tenant}/discovery/v2.0/keys` | Serves the shared synthetic RS256 signing key. |

Codes expire after 60 seconds and bind the tenant, client, redirect URI and optional PKCE challenge. Request `openid` for an ID token with the supplied nonce, client audience, tenant ID and issuer `https://login.microsoftonline.com/{tenant}/v2.0`. Repeated sign-ins use the same synthetic `oid` of `00000000-0000-0000-0000-000000000001` within each tenant. Request `offline_access` for a refresh token bound to the tenant and client. Delegated tokens use the Graph audience. Graph user listings and lookups stay within the issuing directory.

For client credentials, send `client_id`, `client_secret`, `grant_type=client_credentials` and one supported `scope`. The simulator uses the resource URL as the audience and issues only an access token. These app tokens cannot access Graph.

| Scope | Synthetic token audience |
|-------|--------------------------|
| `https://database.windows.net/.default` | `https://database.windows.net` |
| `https://api.fabric.microsoft.com/.default` | `https://api.fabric.microsoft.com` |

See Microsoft’s [OpenID Connect endpoints](https://learn.microsoft.com/en-us/entra/identity-platform/v2-protocols-oidc), [authorization code flow](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-auth-code-flow) and [client credentials flow](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-client-creds-grant-flow).

### Graph (Bearer required)

| Method | Route | Description |
|--------|-------|-------------|
| GET | `/v1.0/me` | Current user profile (`id`, `displayName`, `userPrincipalName`, `mail`, …). |
| GET | `/v1.0/users` | List directory users. Supports `$top`/`$skipToken` paging via `@odata.nextLink`. |
| POST | `/v1.0/users` | Create a user (stateful, returns 201). |
| GET | `/v1.0/users/{id}` | Get user by id or UPN. |
| GET | `/v1.0/applications` | List app registrations. Supports `$top`/`$skipToken` paging via `@odata.nextLink`. |
| GET | `/v1.0/servicePrincipals` | List service principals (enterprise apps). Supports `$top`/`$skipToken` paging via `@odata.nextLink`. |

## Key shapes

- Access tokens issued through `/common` are verifiable JWTs (`header.payload.signature`): signed with RS256 using a fixed mock RSA keypair (`kid: mock-entra-kid-1`), with claims `sub`, `name`, `scp`, `nonce`, `iss: https://login.microsoftonline.com/mock-tenant/v2.0`, `aud` (the client_id the token was issued to) and `iat`/`exp` (`now`/`now + 3599`). Verify them against `GET /common/discovery/v2.0/keys`.
- Inbound Bearer tokens are verified **cryptographically**, not just by store lookup: the RS256 signature over `header.payload` is checked with `crypto.rsa_verify` against the JWKS public key, the JOSE header must carry the matching `kid`, and the `exp` (vs `clock.now_unix()`), `iss` and `aud` claims are enforced (`aud` is cross-checked against the audience recorded at mint time). Bearer tokens also carry an `expires_at` (unix) of `now + 3599` on their store doc, matching the advertised `expires_in`. A missing, unknown, forged, or expired token returns `401` with `{error:{code: "InvalidAuthenticationToken", message}}`.
- User objects use `userPrincipalName` (UPN), not `email`.
- Listings use `"value": [...]` arrays with `@odata.context`.
- Admin consent is modeled via `prompt=admin_consent` on the authorize endpoint.

## Pagination

List endpoints (`/v1.0/users`, `/v1.0/applications`, `/v1.0/servicePrincipals`) follow Microsoft Graph's OData cursor convention: pass `$top` (page size) and round-trip the opaque `$skipToken` from `@odata.nextLink`. When `$top` is missing or `<= 0`, paging is disabled and the whole list is returned (no `@odata.nextLink`) — matching unpaginated Graph-style behavior.

## Usage

```bash
stunt init
# Add to your stunt.yaml:
#   entra:
#     adapter: ./adapters/entra-id-style
stunt up
```

All data is synthetic. See [DISCLAIMER](DISCLAIMER).

When `openid` is requested, token responses also include a real RS256 identity token with `oid`, `tid`, `sub`, `email`, `name`, issuer and audience claims. The `/common` routes use the synthetic tenant `mock-tenant`. `GET /v1.0/me/photos/{size}/$value` validates the delegated bearer token then returns Graph `ImageNotFound`, modeling an account without a profile photo.
