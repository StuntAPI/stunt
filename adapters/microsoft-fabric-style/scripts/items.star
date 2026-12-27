def on_warehouse(req):
    return _items(req, "Warehouse")

def on_snapshot(req):
    return _items(req, "WarehouseSnapshot")

def _items(req, kind):
    items = store_collection("items")
    if len(req.params) == 1:
        err = _guard(req)
        if err:
            return err
        if req.method == "GET":
            return _list(req, kind, items.list())
        return _create(req, kind, items)
    item, err = _lookup(req, kind)
    if err:
        return err
    if req.method in ("GET", "PATCH") and kind == "Warehouse":
        item["properties"]["connectionString"] = _connection_string(item["id"])
    if req.method == "DELETE":
        if req.query.get("hardDelete", "false").lower() not in ("true", "false"):
            return _invalid("hardDelete must be a boolean.")
        if kind == "Warehouse":
            for child in items.list():
                if child["properties"].get("parentWarehouseId") == item["id"]:
                    return _error(409, "ItemInUse", "Delete the warehouse snapshots first.")
            points = store_collection("restore_points")
            for point in points.list():
                if point["warehouse"] == item["id"]:
                    points.delete(point["id"])
            store_kv_delete("fabric", "definition/" + item["id"])
            store_kv_delete("fabric", "audit/" + item["id"])
        items.delete(item["id"])
        return respond(200)
    if req.method == "PATCH":
        fields, err = _fields(req.body, item, items)
        if err:
            return err
        if kind == "Warehouse":
            item["properties"]["lastUpdatedTime"] = clock.now_rfc3339()
        elif "properties" in req.body:
            props = req.body["properties"]
            if type(props) != "dict" or not _timestamp(props.get("snapshotDateTime")):
                return _invalid("Supply a snapshotDateTime in UTC.")
            item["properties"]["snapshotDateTime"] = props["snapshotDateTime"]
        item.update(fields)
        items.update(item["id"], item)
    return respond(200, item)

def _list(req, kind, docs):
    root = req.query.get("rootFolderId")
    recursive = req.query.get("recursive", "true").lower()
    if recursive not in ("true", "false") or (root != None and not _guid(root)):
        return _invalid("Expected a rootFolderId UUID and a boolean recursive flag.")
    filters = "rootFolderId=" + root + "&" if root else ""
    if recursive == "false":
        filters += "recursive=false&"
    values = [d for d in docs if d["type"] == kind and ((not root and recursive == "true") or d.get("folderId") == root)]
    if kind == "Warehouse":
        for item in values:
            item["properties"]["connectionString"] = _connection_string(item["id"])
    return _page(req, values, filters)

def _fields(body, item, items):
    fields, err = _metadata(body, item)
    if err:
        return None, err
    for other in items.list():
        if other["id"] != item.get("id") and fields["displayName"].lower() == other["displayName"].lower():
            return None, _error(409, "ItemDisplayNameAlreadyInUse", "Choose another displayName.")
    return fields, None

def _timestamp(value):
    return type(value) == "string" and len(value) >= 20 and value[4] == "-" and value[7] == "-" and value[10] == "T" and value.endswith("Z")

def _create(req, kind, items):
    body = req.body
    item, err = _fields(body, {}, items)
    if err:
        return err
    if body.get("folderId") != None:
        if not _guid(body["folderId"]):
            return _invalid("folderId must be a UUID.")
        item["folderId"] = body["folderId"]
    if "sensitivityLabelSettings" in body:
        label = body["sensitivityLabelSettings"]
        if type(label) != "dict" or not _guid(label.get("labelId")):
            return _invalid("Provide a sensitivity label UUID.")
        item["sensitivityLabel"] = {"id": label["labelId"]}
    payload = body.get("creationPayload", {})
    if type(payload) != "dict" or ("definition" in body and "creationPayload" in body):
        return _invalid("Provide a creationPayload object or a definition.")
    props = {"connectionString": _CONNECTION}
    now = clock.now_rfc3339()
    if kind == "WarehouseSnapshot":
        parent = payload.get("parentWarehouseId")
        if type(parent) != "string" or not parent:
            return _invalid("Provide a parentWarehouseId.")
        warehouse = items.get(parent)
        if not warehouse or warehouse["type"] != "Warehouse":
            return _error(404, "ItemNotFound", "Parent warehouse not found.")
        timestamp = payload.get("snapshotDateTime", now)
        if not _timestamp(timestamp):
            return _invalid("Supply a snapshotDateTime in UTC.")
        props.update({"parentWarehouseId": parent, "snapshotDateTime": timestamp})
    else:
        collations = ["Latin1_General_100_BIN2_UTF8", "Latin1_General_100_CI_AS_KS_WS_SC_UTF8"]
        collation = payload.get("collationType") if "creationPayload" in body else collations[0]
        if collation not in collations:
            return _invalid("Unsupported collationType.")
        props.update({"collationType": collation, "createdDate": now, "lastUpdatedTime": now})
    definition = body.get("definition")
    if "definition" in body and (kind != "Warehouse" or not _valid_definition(definition)):
        return _error(400, "CorruptedPayload", "Provide a warehouse definition with InlineBase64 parts.")
    item.update({"id": _new_id(), "type": kind, "workspaceId": _WORKSPACE["id"], "properties": props})
    if kind == "Warehouse":
        item["properties"]["connectionString"] = _connection_string(item["id"])
    items.insert(item)
    if definition:
        store_kv_set("fabric", "definition/" + item["id"], json.encode(definition))
    return _complete(req, 201, item)

def on_connection_string(req):
    item, err = _lookup(req)
    if err:
        return err
    link = req.query.get("privateLinkType", "None")
    guest = req.query.get("guestTenantId")
    if link not in ("Workspace", "None") or (guest != None and not _guid(guest)):
        return _invalid("Invalid privateLinkType or guestTenantId.")
    transport = req.query.get("transport", "tls")
    # Private link and guest tenants are metadata fixtures only. Do not
    # direct them to a listener with a certificate for a different host.
    if link == "Workspace" or guest:
        if transport != "tls":
            return _invalid("Plaintext is available only on the local endpoint.")
        prefix = "private." if link == "Workspace" else ""
        if guest:
            prefix += guest + "."
        return respond(200, {"connectionString": prefix + _CONNECTION})
    connection = _connection_string(item["id"], transport)
    if connection == None:
        return _invalid("Use transport=tls, or enable tds_plaintext for a local plaintext connection.")
    return respond(200, {"connectionString": connection})

def _valid_definition(definition):
    if type(definition) != "dict" or definition.get("format", "sqlproj") not in ("sqlproj", "dacpac"):
        return False
    parts = definition.get("parts")
    if type(parts) != "list" or not parts:
        return False
    for part in parts:
        if type(part) != "dict" or part.get("payloadType") != "InlineBase64":
            return False
        if type(part.get("path")) != "string" or not part["path"] or type(part.get("payload")) != "string" or crypto.base64_decode(part["payload"]) == None:
            return False
    return True

def on_definition(req):
    item, err = _lookup(req)
    if err:
        return err
    key = "definition/" + item["id"]
    if req.path.endswith("/updateDefinition"):
        if type(req.body) != "dict" or not _valid_definition(req.body.get("definition")):
            return _error(400, "CorruptedPayload", "Provide a warehouse definition with InlineBase64 parts.")
        store_kv_set("fabric", key, json.encode(req.body["definition"]))
        return _complete(req, 200)
    fmt = req.query.get("format", "sqlproj")
    if fmt not in ("sqlproj", "dacpac"):
        return _invalid("Use sqlproj or dacpac.")
    raw = store_kv_get("fabric", key)
    if raw:
        definition = json.decode(raw)
        if definition.get("format", "sqlproj") != fmt:
            return _error(400, "OperationNotSupportedForItem", "Request the stored definition format.")
    else:
        path = "sqldw.sqlproj" if fmt == "sqlproj" else "definition.dacpac"
        content = "<Project />" if fmt == "sqlproj" else "Synthetic warehouse package"
        definition = {"format": fmt, "parts": [{"path": path, "payloadType": "InlineBase64", "payload": crypto.base64_encode(content)}]}
    return _complete(req, 200, {"definition": definition})
