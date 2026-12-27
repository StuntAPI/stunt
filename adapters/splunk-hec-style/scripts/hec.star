def _auth(req):
    value = req.headers.get("Authorization", "")
    return value.startswith("Splunk ") and len(value) > 7

def _decode_stream(raw):
    values = []
    start = -1
    depth = 0
    in_string = False
    escaped = False
    for i in range(len(raw)):
        ch = raw[i]
        if start < 0:
            if ch == " " or ch == "\t" or ch == "\r" or ch == "\n":
                continue
            if ch != "{" and ch != "[":
                return None
            start = i
            depth = 1
            in_string = False
            escaped = False
            continue
        if in_string:
            if escaped:
                escaped = False
            elif ch == "\\":
                escaped = True
            elif ch == "\"":
                in_string = False
            continue
        if ch == "\"":
            in_string = True
        elif ch == "{" or ch == "[":
            depth += 1
        elif ch == "}" or ch == "]":
            depth -= 1
            if depth < 0:
                return None
            if depth == 0:
                decoded = json_safe_decode(raw[start:i + 1])
                if decoded == None:
                    return None
                values.append(decoded)
                start = -1
    if start >= 0:
        return None
    return values

def on_event(req):
    if not _auth(req):
        return respond(401, {"text": "Unauthorized", "code": 4})
    body = req.body
    events = []
    if type(body) == "dict" and "event" in body:
        events = [body]
    elif type(body) == "list":
        events = body
    else:
        values = _decode_stream(req.raw_body)
        if values == None:
            return respond(400, {"text": "Expected a JSON event object or stream", "code": 6})
        for value in values:
            if type(value) == "list":
                for item in value:
                    events.append(item)
            else:
                events.append(value)
    if len(events) == 0:
        return respond(400, {"text": "At least one event is required", "code": 6})
    for item in events:
        if type(item) != "dict" or "event" not in item:
            return respond(400, {"text": "Every event must include an event field", "code": 6})
    if len(events) > 1000:
        return respond(413, {"text": "Event batch is too large", "code": 6})
    stored = store_collection("events")
    for event in events:
        stored.insert({"event": event.get("event"), "source": event.get("source", ""), "sourcetype": event.get("sourcetype", ""), "host": event.get("host", "")})
    return respond(200, {"text": "Success", "code": 0}, {"Content-Type": "application/json"})

def on_list_events(req):
    return respond(200, {"events": store_collection("events").list()})
