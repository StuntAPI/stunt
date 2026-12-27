def on_upload(req):
    auth = req.headers.get("Authorization", "")
    if not auth.startswith("Bearer ") or len(auth) <= 7:
        return respond(401, {"error": {"code": "Unauthorized", "message": "A bearer token is required."}})
    if req.query.get("api-version", "") != "2023-01-01":
        return respond(400, {"error": {"code": "InvalidApiVersion", "message": "Use api-version=2023-01-01."}})
    if req.params.get("ruleId", "") == "" or req.params.get("stream", "") == "":
        return respond(400, {"error": {"code": "InvalidRequest", "message": "A rule ID and stream are required."}})
    if req.headers.get("Content-Type", "").split(";")[0].strip().lower() != "application/json":
        return respond(415, {"error": {"code": "UnsupportedMediaType", "message": "Use application/json."}})
    records = req.body.get("_batch") if type(req.body) == "dict" else req.body
    if type(records) != "list":
        return respond(400, {"error": {"code": "InvalidRequest", "message": "Expected a JSON array of records."}})
    if len(records) > 1000:
        return respond(413, {"error": {"code": "RequestTooLarge", "message": "At most 1000 records are accepted."}})
    for row in records:
        if type(row) != "dict":
            return respond(400, {"error": {"code": "InvalidRequest", "message": "Every record must be a JSON object."}})
    events = store_collection("events")
    for row in records:
        events.insert({"ruleId": req.params["ruleId"], "stream": req.params["stream"], "record": row})
    return respond(204, None)

def on_list_events(req):
    return respond(200, {"events": store_collection("events").list()})
