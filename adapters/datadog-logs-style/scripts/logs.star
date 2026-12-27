def on_send_logs(req):
    if not req.headers.get("DD-API-KEY", ""):
        return respond(401, {"errors": ["API key is required"]})
    body = req.body
    logs_in = body.get("_batch") if type(body) == "dict" else body
    if type(logs_in) != "list":
        return respond(400, {"errors": ["Expected an array of log objects"]})
    if len(logs_in) > 1000:
        return respond(413, {"errors": ["A request may contain at most 1000 logs"]})
    for item in logs_in:
        if type(item) != "dict" or type(item.get("message")) != "string":
            return respond(400, {"errors": ["Every log must be an object with a string message"]})
    logs = store_collection("logs")
    for item in logs_in:
        logs.insert({"message": item.get("message"), "service": item.get("service", ""), "status": item.get("status", ""), "timestamp": item.get("timestamp", ""), "attributes": item})
    return respond(202, None)

def on_list_logs(req):
    return respond(200, {"data": store_collection("logs").list()})
