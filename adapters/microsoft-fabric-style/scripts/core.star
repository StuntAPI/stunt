def on_workspace(req):
    err = _guard(req)
    if err:
        return err
    if "workspaceId" in req.params:
        return respond(200, _WORKSPACE)
    return _page(req, [_WORKSPACE])

def on_operation(req):
    err = _guard(req)
    if err:
        return err
    op_id = req.params["operationId"]
    ops = store_collection("operations")
    op = ops.get(op_id)
    if not op:
        return _error(404, "OperationNotFound", "Operation not found.")
    if req.path.endswith("/result"):
        if "finished" not in op:
            return _error(409, "OperationNotCompleted", "Poll the operation until it succeeds.")
        return respond(200, op["result"])
    done = "polled" in op
    if not done:
        op["polled"] = True
        ops.update(op_id, op)
    elif "finished" not in op:
        op["finished"] = clock.now_rfc3339()
        ops.update(op_id, op)
    return respond(200, {
        "status": "Succeeded" if done else "Running",
        "percentComplete": 100 if done else 25,
        "createdTimeUtc": op["created"],
        "lastUpdatedTimeUtc": op.get("finished", op["created"]),
    }, _operation_headers(req, op_id, done))
