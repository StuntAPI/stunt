def on_get_adjustment(req):
    return _retrieve(req, "adjustments")

def on_create_adjustment(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    tid = body.get("transaction_id")
    if not _text(tid) or not _text(body.get("reason")):
        return _error(400, "bad_request", "Supply a transaction ID and reason.")
    if body.get("type") != "full" or body.get("action") != "refund" or body.get("items") != None:
        return _error(400, "bad_request", "Only full refunds are supported.")
    txn = store_collection("transactions").get(tid)
    if txn == None:
        return _error(404, "not_found", "Unknown transaction.")
    if txn["status"] != "completed":
        return _error(400, "bad_request", "Complete the transaction before requesting a refund.")

    # POST /adjustments has no path key to serialize on. Reserve the entire
    # refundable balance atomically, including while approval is pending.
    if store_kv_incr("full_refunds", tid) != 1:
        return _error(400, "bad_request", "Transaction already refunded.")
    total = txn["details"]["totals"]["grand_total"]
    now = clock.now_rfc3339()
    doc = {
        "id": _id("adj"),
        "action": "refund",
        "type": "full",
        "transaction_id": tid,
        "reason": body["reason"],
        "currency_code": txn["currency_code"],
        "status": "pending_approval",
        "items": [{"id": _id("adjitm"), "item_id": txn["details"]["line_items"][0]["id"], "type": "full", "amount": total}],
        "totals": {"total": total, "currency_code": txn["currency_code"]},
        "created_at": now,
        "updated_at": now,
    }
    adjustments = store_collection("adjustments")
    adjustments.insert(doc)
    _emit("adjustment.created", doc)

    # Compress sandbox review time while keeping both webhook transitions.
    created = dict(doc)
    doc["status"] = "approved"
    doc["updated_at"] = clock.now_rfc3339()
    adjustments.update(doc["id"], doc)
    _emit("adjustment.updated", doc)
    return _response(201, created)
