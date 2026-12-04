# Synthetic OAuth-app sign-in, separate from GitHub App installation tokens.
def on_authorize(req):
    q = req["query"]
    client = q.get("client_id", "")
    redirect = q.get("redirect_uri", "")
    state = q.get("state", "")
    if client == "" or redirect == "" or "#" in redirect or state == "":
        return respond(400, {"error": "invalid_request"})
    challenge = q.get("code_challenge", "")
    method = q.get("code_challenge_method", "")
    if challenge or method:
        if method != "S256":
            return respond(400, {"error": "unsupported_response_type", "error_description": "code_challenge_method must be S256"})
        if len(challenge) != 43 or any([c not in _OAUTH_BASE64URL for c in challenge.elems()]):
            return respond(400, {"error": "invalid_request", "error_description": "code_challenge must be a base64url-encoded SHA-256 digest"})
    code = "stunt_oauth_code_" + str(store_kv_incr("oauth", "code_seq"))
    store_collection("oauth_codes").insert({"id": code, "client_id": client, "redirect_uri": redirect, "scope": q.get("scope", ""), "code_challenge": challenge, "code_challenge_method": method, "expires_at": clock.now_unix() + 600})
    return respond(302, headers={"Location": _oauth_callback(redirect, code, state)})

_OAUTH_BASE64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

def _oauth_escape_byte(byte):
    digits = "0123456789ABCDEF"
    return "%" + digits[byte // 16] + digits[byte % 16]

def _oauth_callback(redirect, code, state):
    base, _, query = redirect.partition("?")
    params = []
    for param in query.split("&"):
        if not param:
            continue
        name = param.partition("=")[0]
        # Reserved names can also appear with percent-encoded ASCII letters.
        for ch in "codesta".elems():
            escaped = _oauth_escape_byte(ord(ch))
            name = name.replace(escaped, ch).replace(escaped.lower(), ch)
        if name not in ["code", "state"]:
            params.append(param)
    encoded_state = []
    for byte in bytes(state).elems():
        ch = chr(byte)
        encoded_state.append(ch if ch in _OAUTH_BASE64URL + ".~" else _oauth_escape_byte(byte))
    params.extend(["code=" + code, "state=" + "".join(encoded_state)])
    return base + "?" + "&".join(params)

def on_token(req):
    body = req["body"] or {}
    if body.get("client_secret", "") != _TEST_OAUTH_CLIENT_SECRET or not body.get("client_id", ""):
        return respond(400, {"error": "incorrect_client_credentials"})
    code = body.get("code", "")
    codes = store_collection("oauth_codes")
    doc = codes.get(code)
    if doc == None or doc["expires_at"] <= clock.now_unix():
        return respond(400, {"error": "bad_verification_code"})
    if body["client_id"] != doc["client_id"]:
        return respond(400, {"error": "incorrect_client_credentials"})
    if body.get("redirect_uri", doc["redirect_uri"]) != doc["redirect_uri"]:
        return respond(400, {"error": "redirect_uri_mismatch"})
    challenge = doc["code_challenge"]
    if challenge != "":
        verifier = body.get("code_verifier", "")
        if doc["code_challenge_method"] != "S256" or crypto.sha256(verifier, encoding="base64url") != challenge:
            return respond(400, {"error": "bad_verification_code"})
    codes.delete(code)
    seq = store_kv_incr("oauth", "token_seq")
    token = "stunt_oauth_access_" + str(seq)
    store_collection("oauth_tokens").insert({"id": token, "user_id": str(seq), "scope": doc["scope"]})
    _register_credential(token, "oauth", _FAR_FUTURE_SECS)
    return respond(200, {"access_token": token, "token_type": "bearer", "scope": doc["scope"]})

def _oauth_user(req):
    token = _token(req)
    if not _credential_valid(token, "oauth"):
        return None
    return store_collection("oauth_tokens").get(token)

def on_user(req):
    user = _oauth_user(req)
    if user == None:
        return respond(401, {"message": "Bad credentials"})
    uid = user["user_id"]
    return respond(200, {"id": int(uid), "login": "stunt-user-" + uid, "name": "Stunt User " + uid, "email": None, "avatar_url": "https://avatars.example.test/stunt/" + uid})

def on_emails(req):
    user = _oauth_user(req)
    if user == None:
        return respond(401, {"message": "Bad credentials"})
    return respond(200, [{"email": "stunt-user-" + user["user_id"] + "@example.test", "primary": True, "verified": True, "visibility": "private"}])
