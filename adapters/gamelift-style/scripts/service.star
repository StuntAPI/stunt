# The two AWS transports share one placement state machine. Only the fixture
# endpoint can choose the outcome of an asynchronous placement.

def on_rpc(req):
    if req.headers.get("Smithy-Protocol") != "rpc-v2-cbor" or req.headers.get("Content-Type") != "application/cbor":
        return respond(415)
    return _dispatch(req, req.params["operation"], cbor.decode(req.raw_body), True)

def on_json(req):
    target = req.headers.get("X-Amz-Target", "")
    if not target.startswith("GameLift."):
        return _reply(_error("UnknownOperationException", "Expected a GameLift target."), False)
    return _dispatch(req, target[len("GameLift."):], req.body, False)

def on_transition(req):
    if req.headers.get("X-Stunt-Fixture") != "1":
        return respond(403)
    body = req.body
    if type(body) != "dict" or body.get("status") not in _EVENTS:
        return respond(400, {"error": "Choose FULFILLED, TIMED_OUT, CANCELLED or FAILED."})
    row = _placement(req.params["id"])
    if row == None:
        return respond(404, {"error": "Placement not found."})
    status = body["status"]
    if row["placement"]["Status"] not in ("PENDING", status):
        return respond(409, {"error": "Placement already completed."})
    if row["placement"]["Status"] == "PENDING":
        _finish(row, status)
    return respond(200, row["notification"])
