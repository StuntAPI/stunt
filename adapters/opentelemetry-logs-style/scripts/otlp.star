def on_export_logs(req):
    content_type = req.headers.get("Content-Type", "").split(";")[0].strip().lower()
    if content_type != "application/json":
        return respond(415, {"error": "this receiver supports OTLP/HTTP JSON only"}, {"Content-Type": "application/json"})
    body = req.body
    if type(body) != "dict" or type(body.get("resourceLogs", [])) != "list":
        return respond(400, {"error": "expected an OTLP ExportLogsServiceRequest JSON object with resourceLogs"}, {"Content-Type": "application/json"})
    resource_logs = body.get("resourceLogs", [])
    if len(resource_logs) > 1000:
        return respond(413, {"error": "too many resourceLogs entries"}, {"Content-Type": "application/json"})
    for resource in resource_logs:
        if type(resource) != "dict" or type(resource.get("scopeLogs", [])) != "list":
            return respond(400, {"error": "resourceLogs entries must contain scopeLogs arrays"}, {"Content-Type": "application/json"})
    store_collection("exports").insert({"resourceLogs": resource_logs})
    return respond(200, {}, {"Content-Type": "application/json"})

def on_list_logs(req):
    return respond(200, {"exports": store_collection("exports").list()})
