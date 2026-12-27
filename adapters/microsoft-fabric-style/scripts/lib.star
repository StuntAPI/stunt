def _uuid(n):
    return "00000000-0000-4000-8000-" + ("000000000000" + str(n))[-12:]

def _new_id():
    return _uuid(1 + store_kv_incr("fabric", "sequence"))

_WORKSPACE = {"id": _uuid(1), "displayName": "Local analytics", "type": "Workspace", "description": ""}
_CONNECTION = "local.datawarehouse.fabric.invalid"
def _connection_string(database_id, transport = "tls", host = "localhost"):
    if transport == "tls":
        address = fabric_tds_address()
        encryption = "Mandatory;TrustServerCertificate=False"
    elif transport == "plaintext":
        address = fabric_tds_plain_address()
        if not address:
            return None
        encryption = "disable"
    else:
        return None
    return "Server=" + host + "," + address.split(":")[-1] + ";Database=" + database_id + ";Encrypt=" + encryption + ";"

def _error(status, code, message):
    return respond(status, {"requestId": _new_id(), "errorCode": code, "message": message})

def _invalid(message):
    return _error(400, "InvalidRequest", message)

def _guard(req):
    auth = req.headers.get("Authorization", "").split()
    if len(auth) != 2 or auth[0].lower() != "bearer":
        return _error(401, "Unauthorized", "Supply a synthetic bearer token.")
    if req.params.get("workspaceId", _WORKSPACE["id"]) != _WORKSPACE["id"]:
        return _error(404, "WorkspaceNotFound", "Workspace not found.")
    return None

def _lookup(req, kind = "Warehouse"):
    err = _guard(req)
    if err:
        return None, err
    item_id = req.params.get("warehouseId") or req.params.get("warehouseSnapshotId") or req.params.get("itemId")
    item = store_collection("items").get(item_id)
    if not item or item["type"] != kind:
        return None, _error(404, "ItemNotFound", "Item not found.")
    return item, None

def _guid(value):
    if type(value) != "string" or len(value) != 36:
        return False
    if [len(part) for part in value.split("-")] != [8, 4, 4, 4, 12]:
        return False
    for ch in value.lower().elems():
        if ch not in "0123456789abcdef-":
            return False
    return True

def _page(req, docs, filters = ""):
    values, token = paginate(docs, 2, req.query.get("continuationToken"))
    if values == None:
        return _error(400, "InvalidContinuationToken", "Use the continuation token returned by the previous page.")
    body = {"value": values}
    if token:
        body["continuationToken"] = token
        body["continuationUri"] = "http://" + req.host + req.path + "?" + filters + "continuationToken=" + token
    return respond(200, body)

def _operation_headers(req, op_id, done):
    location = "http://" + req.host + "/v1/operations/" + op_id
    headers = {"Location": location, "x-ms-operation-id": op_id}
    if done:
        headers["Location"] += "/result"
    else:
        headers["Retry-After"] = "1"
    return headers

# Poll-driven progress keeps the async profile independent of wall-clock delays.
# Capture the original response so subsequent edits don't change the result.
def _complete(req, status, result = None):
    if profile_active() != "async":
        return respond(status, result)
    op_id = _new_id()
    store_collection("operations").insert({"id": op_id, "created": clock.now_rfc3339(), "result": result})
    return respond(202, None, _operation_headers(req, op_id, False))

def _metadata(body, fallback, max_description = 256):
    if type(body) != "dict":
        return None, _invalid("Provide a JSON object.")
    name = body.get("displayName", fallback.get("displayName"))
    desc = body.get("description", fallback.get("description", ""))
    if type(name) != "string" or not name.strip():
        return None, _invalid("Provide a nonempty displayName.")
    if type(desc) != "string" or len(list(desc.codepoints())) > max_description:
        return None, _invalid("Provide a description of at most %d characters." % max_description)
    return {"displayName": name.strip(), "description": desc}, None
