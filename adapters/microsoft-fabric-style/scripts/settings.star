def on_mode(req):
    err = _guard(req)
    if err:
        return err
    if req.method == "GET":
        return respond(200, {"connectionMode": store_kv_get("fabric", "mode") or "Direct"})
    if type(req.body) != "dict" or req.body.get("connectionMode") not in ("Direct", "Proxy"):
        return _invalid("Set connectionMode to Direct or Proxy.")
    store_kv_set("fabric", "mode", req.body["connectionMode"])
    return respond(200)

def _integer(value):
    return type(value) in ("int", "float") and int(value) == value

def _valid_pools(pools):
    if type(pools) != "list":
        return False
    total = 0
    default = False
    names = {}
    for pool in pools:
        if type(pool) != "dict" or type(pool.get("name")) != "string":
            return False
        name = pool["name"].strip().lower()
        if not name or name in names:
            return False
        names[name] = True
        if type(pool.get("isDefault", False)) != "bool" or type(pool.get("optimizeForReads", True)) != "bool":
            return False
        if pool.get("isDefault"):
            if default:
                return False
            default = True
        if "maxResourcePercentage" in pool:
            n = pool["maxResourcePercentage"]
            if not _integer(n) or n < 1:
                return False
            total += n
    return total <= 100

def on_pools(req):
    err = _guard(req)
    if err:
        return err
    stored = store_kv_get("fabric", "pools")
    config = json.decode(stored) if stored else {"customSQLPoolsEnabled": False, "customSQLPools": []}
    if req.method == "GET":
        return respond(200, config)
    body = req.body
    if type(body) != "dict" or type(body.get("customSQLPoolsEnabled", False)) != "bool":
        return _invalid("Provide SQL pool settings with a boolean customSQLPoolsEnabled.")
    if "customSQLPools" in body and not _valid_pools(body["customSQLPools"]):
        return _invalid("Use unique pool names, at most one default, and at most 100 percent total allocation.")
    for key in ["customSQLPools", "customSQLPoolsEnabled"]:
        if key in body:
            config[key] = body[key]
    store_kv_set("fabric", "pools", json.encode(config))
    return respond(200)

def on_audit(req):
    item, err = _lookup(req)
    if err:
        return err
    key = "audit/" + item["id"]
    raw = store_kv_get("fabric", key)
    audit = json.decode(raw) if raw else {"state": "Disabled", "retentionDays": 0, "auditActionsAndGroups": []}
    body = req.body
    if req.method == "GET":
        return respond(200, audit)
    if req.method == "POST":
        # The HTTP dispatcher wraps array bodies under _batch. Decode the
        # wire value to distinguish an actual array from an object with that key.
        body = json_safe_decode(req.raw_body)
        if type(body) != "list" or not all([type(s) == "string" and s.strip() for s in body]):
            return _invalid("Provide a list of audit action and group names.")
        audit["auditActionsAndGroups"] = body
        store_kv_set("fabric", key, json.encode(audit))
        return respond(200)
    if type(body) != "dict" or body.get("state", audit["state"]) not in ("Enabled", "Disabled"):
        return _invalid("Use Enabled or Disabled for the audit state.")
    days = body.get("retentionDays", audit["retentionDays"])
    if not _integer(days) or days < 0:
        return _invalid("retentionDays must be a nonnegative integer.")
    predicate = body.get("predicateExpression", "")
    if type(predicate) != "string" or len(list(predicate.codepoints())) > 3000:
        return _invalid("Provide a predicate of at most 3000 characters.")
    for field in ["state", "retentionDays", "predicateExpression"]:
        if field in body:
            audit[field] = body[field]
    store_kv_set("fabric", key, json.encode(audit))
    return respond(200, audit)
