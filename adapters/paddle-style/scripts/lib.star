# Public simulator fixture. Never use as a real destination secret.
_SECRET = "pdl_ntfset_stunt_mock_0123456789abcdef0123456789abcdef"

def _id(prefix):
    n = str(store_kv_incr("paddle", prefix))
    return prefix + "_" + "0" * (26 - len(n)) + n

def _reply(status, payload):
    suffix = _id("req")[-12:]
    request_id = "00000000-0000-4000-8000-" + suffix
    payload["meta"] = {"request_id": request_id}
    return respond(status, payload, {"Request-Id": request_id})

def _response(status, data):
    return _reply(status, {"data": data})

def _error(status, code, detail):
    return _reply(status, {
        "error": {"type": "request_error", "code": code, "detail": detail},
    })

def _auth(req):
    auth = (req.get("headers") or {}).get("Authorization") or ""
    prefix = "Bearer pdl_sdbx_apikey_"
    if not auth.startswith(prefix) or not auth[len(prefix):].strip():
        return _error(401, "invalid_token", "Provide a sandbox bearer token.")
    return None

def _retrieve(req, collection):
    err = _auth(req)
    if err:
        return err
    doc = store_collection(collection).get(req["params"]["id"])
    if doc == None:
        return _error(404, "not_found", "Unknown resource.")
    return _response(200, doc)

def _emit(kind, data):
    body = json.encode({
        "event_id": _id("evt"),
        "notification_id": _id("ntf"),
        "event_type": kind,
        "occurred_at": clock.now_rfc3339(),
        "data": data,
    })
    stamp = str(clock.now_unix())
    sig = crypto.hmac_sha256(_SECRET, stamp + ":" + body)
    events_emit_raw(kind, body, {"Paddle-Signature": "ts=" + stamp + ";h1=" + sig})

def _object(value):
    return value if type(value) == "dict" else {}

def _text(value):
    return type(value) == "string" and len(value.strip()) > 0
