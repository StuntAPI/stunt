def on_get_adjustment(req):
    return _retrieve(req, "adjustments", "adjustment_id")

def on_list_adjustments(req):
    return _list(req, "adjustments")

def on_get_adjustment_credit_note(req):
    err = _auth(req)
    if err:
        return err
    doc = store_collection("adjustments").get(req["params"]["adjustment_id"])
    if not doc:
        return _error(404, "not_found", "Unknown adjustment.")
    if doc["status"] != "approved" or doc["action"] not in ["refund", "credit"]:
        return _error(400, "bad_request", "Credit note unavailable.")
    return _txn_pdf(req, "credit_notes", doc["id"])

def _adjustment_lines(txn, body):
    # The route lock covers the balance check and insertion together.
    remaining = {line["id"]: int(line["totals"]["total"]) for line in txn["details"]["line_items"]}
    for prior in store_collection("adjustments").list():
        if prior["transaction_id"] != txn["id"]:
            continue
        if prior["status"] == "pending_approval":
            return None, None, _error(400, "bad_request", "An adjustment is awaiting approval.")
        if prior["status"] == "approved":
            for item in prior["items"]:
                remaining[item["item_id"]] -= int(item["amount"])
    requested = body.get("items")
    if body.get("type") == "full":
        requested = [{"item_id": key, "type": "full"} for key, value in remaining.items() if value > 0]
    seen = {}
    items = []
    total = 0
    for raw in requested:
        item = _object(raw)
        key = item.get("item_id")
        kind = item.get("type")
        if not _text(key) or key not in remaining or key in seen or kind not in ["full", "partial"]:
            return None, None, _error(400, "bad_request", "Invalid or duplicate adjustment item.")
        seen[key] = True
        amount = item.get("amount")
        if kind == "full" and amount == None:
            amount = str(remaining[key])
        elif kind != "partial" or not _txn_money(amount):
            return None, None, _error(400, "bad_request", "Supply an amount only for a partial item.")
        if int(amount) <= 0 or int(amount) > remaining[key]:
            return None, None, _error(400, "bad_request", "Adjustment exceeds the remaining amount.")
        total += int(amount)
        items.append({
            "id": _id("adjitm"), "item_id": key, "type": kind, "amount": amount, "proration": None,
            "totals": {"subtotal": amount, "tax": "0", "total": amount},
        })
    if total == 0:
        return None, None, _error(400, "bad_request", "No adjustable balance remains.")
    return items, total, None

def on_create_adjustment(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    tid = body.get("transaction_id")
    action = body.get("action")
    kind = body.get("type", "partial")
    requested = body.get("items")
    if not _text(tid) or len(tid) != 30 or not tid.startswith("txn_") or not _text(body.get("reason")):
        return _error(400, "bad_request", "Supply a transaction ID and reason.")
    if kind not in ["full", "partial"] or action not in ["credit", "refund"] or body.get("tax_mode", "internal") not in ["internal", "external"]:
        return _error(400, "bad_request", "Invalid adjustment type, action or tax mode.")
    if (kind == "full" and requested != None) or (kind == "partial" and (type(requested) != "list" or not requested or len(requested) > 100)):
        return _error(400, "bad_request", "Supply items only for partial adjustments.")
    transactions = store_collection("transactions")
    txn = transactions.get(tid)
    if txn == None:
        return _error(404, "not_found", "Unknown transaction.")
    if action == "refund" and txn["status"] != "completed":
        return _error(400, "bad_request", "Complete the transaction before requesting a refund.")
    if action == "credit" and (txn["collection_mode"] != "manual" or txn["status"] not in ["billed", "past_due"]):
        return _error(400, "bad_request", "Credits require an outstanding manual invoice.")
    items, amount, err = _adjustment_lines(txn, body)
    if err:
        return err
    total = str(amount)
    now = clock.now_rfc3339()
    doc = {
        "id": _id("adj"), "action": action, "type": kind, "transaction_id": tid,
        "customer_id": txn["customer_id"], "subscription_id": txn["subscription_id"],
        "reason": body["reason"], "currency_code": txn["currency_code"],
        "status": "pending_approval" if action == "refund" else "approved",
        "items": items, "payout_totals": None, "tax_rates_used": [],
        "totals": {"subtotal": total, "tax": "0", "total": total, "currency_code": txn["currency_code"], "earnings": total, "fee": "0", "retained_fee": "0"},
        "created_at": now, "updated_at": now,
    }
    adjustments = store_collection("adjustments")
    adjustments.insert(doc)
    _emit("adjustment.created", doc)
    created = dict(doc)
    if action == "refund":
        # Compress sandbox review time while keeping both webhook transitions.
        doc["status"] = "approved"
        doc["updated_at"] = clock.now_rfc3339()
        adjustments.update(doc["id"], doc)
    details = txn["details"]
    remaining = int(details["adjusted_totals"]["grand_total"]) - amount
    details["adjusted_totals"] = _txn_adjusted(txn["currency_code"], remaining)
    if action == "credit":
        details["totals"]["balance"] = str(remaining)
    transactions.update(tid, txn)
    if action == "refund":
        _emit("adjustment.updated", doc)
    return _response(201, created)
