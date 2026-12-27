def _bulk_error(reason):
    return respond(400, {"error": {"type": "parse_exception", "reason": reason}, "status": 400})

def _authorized(req):
    value = req.headers.get("Authorization", "")
    return (value.startswith("ApiKey ") and len(value) > 7) or (value.startswith("Basic ") and len(value) > 6)

def on_bulk(req):
    if not _authorized(req):
        return respond(401, {"error": {"type": "security_exception", "reason": "authentication required"}, "status": 401})
    raw = req.raw_body
    if raw == "" or not raw.endswith("\n"):
        return _bulk_error("bulk payload must be newline-delimited JSON and end with a newline")
    lines = raw.split("\n")
    if lines[-1] != "":
        return _bulk_error("bulk payload must end with a newline")
    lines = lines[:-1]
    if len(lines) == 0 or len(lines) % 2 != 0:
        return _bulk_error("each index or create action must have a source line")
    if len(lines) > 2000:
        return respond(413, {"error": {"type": "request_entity_too_large", "reason": "at most 1000 documents are accepted"}, "status": 413})
    items = []
    docs = []
    default_index = req.params.get("index", "")
    i = 0
    while i < len(lines):
        action = json_safe_decode(lines[i])
        source = json_safe_decode(lines[i + 1])
        if action == None or source == None:
            return _bulk_error("invalid NDJSON action or source line")
        if type(action) != "dict" or type(source) != "dict":
            return _bulk_error("action and source lines must be JSON objects")
        if "index" in action:
            operation = "index"
            metadata = action["index"]
            status = 201
        elif "create" in action:
            operation = "create"
            metadata = action["create"]
            status = 201
        else:
            return _bulk_error("only index and create actions are supported")
        if type(metadata) != "dict":
            return _bulk_error("action metadata must be an object")
        index_name = metadata.get("_index", default_index)
        if type(index_name) != "string" or index_name == "":
            return _bulk_error("each action needs an _index or a request index")
        doc_id = metadata.get("_id", "")
        if type(doc_id) != "string" and type(doc_id) != "int":
            return _bulk_error("_id must be a string or integer")
        if doc_id == "":
            doc_id = str(store_kv_incr("bulk", "sequence"))
        docs.append({"_id": str(doc_id), "_index": index_name, "operation": operation, "source": source})
        items.append({operation: {"_index": index_name, "_id": str(doc_id), "status": status, "result": "created"}})
        i += 2
    saved = store_collection("documents")
    for doc in docs:
        saved.insert(doc)
    return respond(200, {"took": 1, "errors": False, "items": items}, {"Content-Type": "application/json"})

def on_list_documents(req):
    return respond(200, {"documents": store_collection("documents").list()})
