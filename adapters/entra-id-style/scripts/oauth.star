# Microsoft identity platform v2.0. The /common flow creates a user per sign-in.
# Single-tenant clients get a stable object ID for repeatable account mappings.

def on_discovery(req):
    tenant = req["params"]["tenant"]
    authority = _LOGIN + tenant
    grants = ["authorization_code", "refresh_token"]
    if tenant != "common":
        grants.append("client_credentials")
    return respond(200, {
        "issuer": _issuer(tenant),
        "authorization_endpoint": authority + "/oauth2/v2.0/authorize",
        "token_endpoint": authority + "/oauth2/v2.0/token",
        "jwks_uri": authority + "/discovery/v2.0/keys",
        "grant_types_supported": grants,
        "response_types_supported": ["code"],
        "response_modes_supported": ["query"],
        "subject_types_supported": ["pairwise"],
        "id_token_signing_alg_values_supported": ["RS256"],
        "token_endpoint_auth_methods_supported": ["client_secret_post"],
        "code_challenge_methods_supported": ["S256"],
    })

def on_jwks(req):
    key = crypto.rsa_public_jwk(_JWT_PUBLIC_KEY)
    key["kid"] = _JWT_KID
    key["alg"] = "RS256"
    key["use"] = "sig"
    return respond(200, {"keys": [key]})

def _encode_state(state):
    digits = "0123456789ABCDEF"
    out = []
    for byte in bytes(state).elems():
        ch = chr(byte)
        out.append(ch if ch in _B64URL + ".~" else "%" + digits[byte // 16] + digits[byte % 16])
    return "".join(out)

def on_authorize(req):
    tenant = req["params"].get("tenant", "common")
    query = req["query"]
    redirect_uri = query.get("redirect_uri", "")
    state = query.get("state", "")
    client_id = query.get("client_id", "")
    if not redirect_uri or "#" in redirect_uri or not state or not client_id:
        return respond(400, {"error": "invalid_request", "error_description": "invalid redirect_uri/state/client_id"})
    if query.get("response_type", "code") != "code" or query.get("response_mode", "query") != "query":
        return respond(400, {"error": "unsupported_response_type"})

    challenge = query.get("code_challenge", "")
    method = query.get("code_challenge_method", "plain")
    if challenge or "code_challenge_method" in query:
        if method == "S256":
            if len(challenge) != 43 or not _b64url_ok(challenge):
                return respond(400, {"error": "invalid_request"})
        elif tenant != "common" or method != "plain" or not challenge:
            return respond(400, {"error": "invalid_request", "error_description": "Use S256 for PKCE."})

    code = "0.AXoA." + _pad6(store_kv_incr("entra", "code_seq")) + "-mock-code"
    store_collection("codes").insert({
        "id": code, "tenant": tenant, "client_id": client_id, "redirect_uri": redirect_uri,
        "scope": query.get("scope", "openid profile User.Read"),
        "admin_consent": query.get("prompt") == "admin_consent",
        "nonce": query.get("nonce", ""),
        "challenge": challenge, "method": method, "expires_at": clock.now_unix() + 60,
    })

    sep = "&" if "?" in redirect_uri else "?"
    location = redirect_uri + sep + "code=" + code + "&state=" + _encode_state(state) + "&session_state=mock-session-state"
    return respond(302, headers={"Location": location})

def on_token(req):
    tenant = req["params"].get("tenant", "common")
    body = req["body"]
    if type(body) != "dict" or any([type(v) != "string" for v in body.values()]):
        return respond(400, {"error": "invalid_request"})
    grant = body.get("grant_type")
    if grant not in ["authorization_code", "refresh_token", "client_credentials"] or (tenant == "common" and grant == "client_credentials"):
        return respond(400, {"error": "unsupported_grant_type", "error_description": "unsupported grant_type"})
    client = body.get("client_id", "")
    if not client.strip() or (not body.get("client_secret", "").strip() and not (tenant == "common" and grant == "refresh_token")):
        return respond(400, {"error": "invalid_client"})

    if grant == "client_credentials":
        return _app_token(tenant, client, body.get("scope", ""))
    if grant == "refresh_token":
        doc = store_collection("refresh_tokens").get(body.get("refresh_token", ""))
        if doc == None or doc.get("tenant") != tenant or doc.get("client_id") != client:
            return respond(400, {"error": "invalid_grant"})
        return _user_tokens(tenant, client, doc["user"], doc["scope"], "")

    codes = store_collection("codes")
    code = body.get("code", "")
    doc = codes.get(code)
    if doc == None or doc.get("tenant") != tenant or doc["expires_at"] <= clock.now_unix():
        return respond(400, {"error": "invalid_grant"})
    if doc["client_id"] != client or doc["redirect_uri"] != body.get("redirect_uri"):
        return respond(400, {"error": "invalid_client", "error_description": "client/redirect_uri mismatch"})
    if doc["challenge"]:
        verifier = body.get("code_verifier", "")
        expected = crypto.sha256(verifier, encoding="base64url") if doc["method"] == "S256" else verifier
        if not verifier or expected != doc["challenge"]:
            return respond(400, {"error": "invalid_grant"})

    # Concurrent requests can both read the code before either deletes it.
    if store_kv_incr("entra_redeemed", code) != 1:
        return respond(400, {"error": "invalid_grant"})
    codes.delete(code)
    return _user_tokens(tenant, client, _sign_in_user(tenant), doc["scope"], doc["nonce"])

def _app_token(tenant, client, scope):
    audiences = {
        "https://database.windows.net/.default": "https://database.windows.net",
        "https://api.fabric.microsoft.com/.default": "https://api.fabric.microsoft.com",
    }
    if scope not in audiences:
        return respond(400, {"error": "invalid_scope"})
    # App-only tokens have no delegated user, refresh token or Graph store entry.
    token = _sign_token(tenant, audiences[scope], {
        "sub": client, "azp": client, "idtyp": "app",
        "jti": str(store_kv_incr("entra", "access_seq")),
    }, clock.now_unix())
    return respond(200, {
        "token_type": "Bearer", "expires_in": _TOKEN_TTL, "ext_expires_in": _TOKEN_TTL,
        "access_token": token,
    })

def _sign_in_user(tenant):
    seq = store_kv_incr("entra", "user_seq") if tenant == "common" else 1
    uid = "00000000-0000-0000-0000-" + _pad6(seq) if tenant == "common" else "00000000-0000-0000-0000-000000000001"
    user = {
        "id": uid,
        "displayName": "Mock User " + str(seq),
        "givenName": "Mock",
        "surname": "User" + str(seq),
        "mail": "mockuser" + str(seq) + "@mock-tenant.onmicrosoft.com",
        "userPrincipalName": "mockuser" + str(seq) + "@mock-tenant.onmicrosoft.com",
        "jobTitle": "Software Engineer",
        "officeLocation": "Building A",
        "accountEnabled": True,
    }
    if tenant == "common":
        store_collection("users").insert(user)
    return user

def _user_tokens(tenant, client, user, scope, nonce):
    now = clock.now_unix()
    audience = client if tenant == "common" else "https://graph.microsoft.com"
    access = _sign_token(tenant, audience, {
        "sub": user["id"], "name": user["displayName"], "scp": scope,
        "azp": client, "nonce": str(store_kv_incr("entra", "access_seq")),
    }, now)
    token_doc = dict(user)
    token_doc.update({
        "id": access, "user_id": user["id"], "scope": scope, "tenant": tenant,
        "client_id": client, "audience": audience, "expires_at": now + _TOKEN_TTL,
    })
    store_collection("tokens").insert(token_doc)

    response = {
        "token_type": "Bearer", "scope": scope, "expires_in": _TOKEN_TTL,
        "ext_expires_in": _TOKEN_TTL, "access_token": access,
    }
    if "offline_access" in scope.split():
        refresh = "OQAABgIA..." + str(store_kv_incr("entra", "refresh_seq")) + "_mock_refresh"
        store_collection("refresh_tokens").insert({
            "id": refresh, "user": user, "tenant": tenant, "client_id": client, "scope": scope,
        })
        response["refresh_token"] = refresh
    if "openid" in scope.split():
        claims = {
            "sub": user["id"], "oid": user["id"], "name": user["displayName"],
            "email": user["mail"], "email_verified": True,
        }
        if nonce:
            claims["nonce"] = nonce
        response["id_token"] = _sign_token(tenant, client, claims, now)
    return respond(200, response)
