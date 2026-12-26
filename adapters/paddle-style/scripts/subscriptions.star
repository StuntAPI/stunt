def _invalid_subscription(message):
    return _error(400, "subscription_invalid_request", message)

def _subscription(req):
    err = _auth(req)
    if err:
        return None, err
    sub = store_collection("subscriptions").get(req["params"]["subscription_id"])
    if not sub:
        return None, _error(404, "not_found", "Unknown subscription.")
    body = req.get("body")
    if body == None and (req.get("raw_body") or "").strip() not in ["", "null"]:
        return None, _invalid_subscription("Supply a JSON object.")
    if req["method"] in ["PATCH", "POST"]:
        allowed = ["items", "customer_id", "address_id", "business_id", "custom_data", "currency_code", "collection_mode", "billing_details", "discount", "next_billed_at", "on_payment_failure", "proration_billing_mode", "scheduled_change"]
        if req["method"] == "POST":
            action = req["path"].split("/")[-1]
            allowed = {
                "cancel": ["effective_from"],
                "pause": ["effective_from", "on_resume", "resume_at"],
                "resume": ["effective_from", "on_resume"],
                "activate": [],
            }.get(action, ["effective_from", "items", "on_payment_failure"])
        if any([k not in allowed for k in (body or {})]):
            return None, _invalid_subscription("Unexpected request field.")
        items = _object(body).get("items", [])
        if type(items) != "list" or len(items) > 100:
            return None, _invalid_subscription("Supply a list of up to 100 items.")
        for raw in items:
            item = _object(raw)
            price = _object(item.get("price"))
            if not item or any([k not in ["price", "price_id", "quantity"] for k in item]) or "id" in price or "id" in _object(price.get("product")) or ("product" in price and "product_id" in price):
                return None, _invalid_subscription("Supply a price ID or a new inline price.")
    err = _apply_due_changes(sub)
    return sub, err

def _save_subscription(sub, details, event = None):
    sub["updated_at"] = clock.now_rfc3339()
    store_collection("subscriptions").update(sub["id"], sub)
    _subscription_history(sub, details)
    if event:
        _emit("subscription." + event, sub)
    _emit("subscription.updated", sub)

def on_list_subscriptions(req):
    err = _auth(req)
    if err:
        return err
    q = req.get("query") or {}
    rows = []
    # A list request has no per-subscription lock. Project due changes here
    # and persist them on the next serialized request for the subscription.
    for sub in store_collection("subscriptions").list():
        err = _apply_due_changes(sub, persist = False)
        if err:
            return err
        if q.get("scheduled_change_action") and _object(sub["scheduled_change"]).get("action") not in q["scheduled_change_action"].split(","):
            continue
        if _date_matches(q, "next_billed_at", sub["next_billed_at"]):
            rows.append(sub)
    return _list_data(req, rows)

def on_list_subscription_history(req):
    sub, err = _subscription(req)
    if err:
        return err
    q = req.get("query") or {}
    rows = []
    for entry in store_collection("subscription_history").list():
        if entry["subscription_id"] != sub["id"]:
            continue
        values = {"actor_type": entry["actor"]["type"], "actor_id": entry["actor"]["id"], "source": entry["source"], "reason": entry["reason"]}
        if any([q.get(k) and v not in q[k].split(",") for k, v in values.items()]):
            continue
        if _date_matches(q, "occurred_at", entry["occurred_at"]):
            rows.append(entry)
    return _list_data(req, rows)

def _subscription_txn(sub, items, preview, origin = "subscription_recurring", zero = False):
    body = {key: sub[key] for key in ["customer_id", "address_id", "business_id", "currency_code", "collection_mode", "billing_details", "custom_data"]}
    body.update({"items": items, "ignore_trials": True, "billing_period": sub["current_billing_period"]})
    if sub["discount"] and not zero and origin != "subscription_charge":
        body["discount_id"] = sub["discount"]["id"]
    txn, err = _prepare_transaction(body, preview = preview, zero_total = zero)
    if err:
        return None, err
    txn.update({"origin": origin, "subscription_id": sub["id"]})
    return txn, None

def _settle(txn):
    return _save_transaction(txn, "billed" if txn["collection_mode"] == "manual" else "completed")

def _projected_transaction(txn, period):
    return {"details": txn["details"], "billing_period": period, "adjustments": []}

def _pending(sub):
    return json.decode(store_kv_get("paddle", "charges_" + sub["id"]) or "[]")

def _projection(sub, include, extra = None, pending = None):
    if "recurring_transaction_details" in include:
        txn, err = _subscription_txn(sub, sub["items"], True)
        if err:
            return err
        sub["recurring_transaction_details"] = txn["details"]
    if "next_transaction" in include:
        sub["next_transaction"] = None
        start = sub["next_billed_at"]
        if start and not sub["scheduled_change"]:
            period = {"starts_at": start, "ends_at": _subscription_end(start, sub["billing_cycle"])}
            txn, err = _subscription_txn(sub, sub["items"] + _pending(sub) + (extra or []), True)
            if err:
                return err
            _include_updates(sub, txn, pending)
            sub["next_transaction"] = _projected_transaction(txn, period)
    return _response(200, sub)

def on_get_subscription(req):
    sub, err = _subscription(req)
    if err:
        return err
    include = (req.get("query") or {}).get("include", "")
    if not include:
        return _response(200, sub)
    fields = include.split(",")
    if any([k not in ["next_transaction", "recurring_transaction_details"] for k in fields]):
        return _invalid_subscription("Unknown subscription include.")
    return _projection(sub, fields)

def on_get_subscription_update_payment_method_transaction(req):
    sub, err = _subscription(req)
    if err:
        return err
    if sub["collection_mode"] != "automatic" or sub["status"] not in ["active", "past_due", "trialing"]:
        return _invalid_subscription("An automatically collected live subscription is required.")
    if sub["status"] == "past_due":
        unpaid = [t for t in store_collection("transactions").list() if t["subscription_id"] == sub["id"] and t["status"] == "past_due"]
        if not unpaid:
            return _error(404, "not_found", "No outstanding transaction.")
        return _response(200, sorted(unpaid, key = lambda t: t["id"])[-1])
    txn, err = _subscription_txn(sub, sub["items"], False, "subscription_payment_method_change", True)
    if err:
        return err
    if not txn["checkout"]:
        txn["checkout"] = {"url": "https://checkout.example.test/?_ptxn=" + txn["id"]}
    return _response(200, _save_transaction(txn, "ready"))

def _set_period(sub, period):
    sub["current_billing_period"] = period
    sub["next_billed_at"] = period["ends_at"] if period else None
    for item in sub["items"]:
        item["next_billed_at"] = sub["next_billed_at"]
        item["updated_at"] = clock.now_rfc3339()
        item["status"] = sub["status"] if period else "inactive"
        if period and sub["status"] == "active":
            item["previously_billed_at"] = period["starts_at"]

def _start_period(sub, start, action, mode, persist = True):
    previous = json.decode(store_kv_get("paddle", "period_" + sub["id"]) or "null")
    continuing = mode == "continue_existing_billing_period" and previous and previous["ends_at"] > start
    period = previous if continuing else {"starts_at": start, "ends_at": _subscription_end(start, sub["billing_cycle"])}
    sub.update({"status": "active", "paused_at": None, "scheduled_change": None})
    _set_period(sub, period)
    if action == "activate":
        sub["first_billed_at"] = start
    if not persist:
        return None
    if not continuing:
        txn, err = _subscription_txn(sub, sub["items"] + _pending(sub), False)
        if err:
            return err
        _include_updates(sub, txn, None)
        _settle(txn)
        for key in ["charges_", "updates_"]:
            store_kv_delete("paddle", key + sub["id"])
    if action == "activate":
        event = "activated"
        detail = {"action": "subscription_activated", "status": "active", "first_billed_at": start, "current_billing_period": period, "next_billed_at": period["ends_at"], "transaction_id": txn["id"]}
    elif action == "renew":
        event = None
        detail = {"action": "subscription_renewed", "current_billing_period": period, "next_billed_at": period["ends_at"], "transaction_id": txn["id"]}
    else:
        event = "resumed"
        detail = {"action": "subscription_resumed", "status": "active", "on_resume": mode}
    _save_subscription(sub, [detail], event)
    return None

def on_activate_subscription(req):
    sub, err = _subscription(req)
    if err:
        return err
    if sub["status"] != "trialing" or sub["collection_mode"] != "automatic":
        return _invalid_subscription("Only an automatically collected trial can be activated.")
    return _start_period(sub, clock.now_rfc3339(), "activate", "start_new_billing_period") or _response(200, sub)

def _schedule(sub, action, when, resume_at, mode):
    kind = "updated" if sub["scheduled_change"] else "added"
    change = {"action": action, "effective_at": when, "resume_at": resume_at}
    sub["scheduled_change"] = change
    store_kv_set("paddle", "mode_" + sub["id"], mode)
    _save_subscription(sub, [{"action": "subscription_scheduled_change_" + kind, "scheduled_change": change}])

def _stop_period(sub, action, when, resume, effective, persist = True):
    sub["scheduled_change"] = None
    if action == "cancel":
        sub.update({"status": "canceled", "canceled_at": when})
        detail = {"action": "subscription_canceled", "effective_from": effective}
    else:
        if persist:
            store_kv_set("paddle", "period_" + sub["id"], json.encode(sub["current_billing_period"]))
        sub.update({"status": "paused", "paused_at": when})
        if resume:
            sub["scheduled_change"] = {"action": "resume", "effective_at": resume, "resume_at": None}
        detail = {"action": "subscription_paused", "effective_from": effective, "status": "paused"}
    _set_period(sub, None)
    if persist and action == "cancel":
        for key in ["charges_", "updates_", "mode_", "period_"]:
            store_kv_delete("paddle", key + sub["id"])
    if persist:
        _save_subscription(sub, [detail], sub["status"])

# Scheduled changes are materialized on access. A pause and its paired
# resume may both have elapsed since the previous read.
def _apply_due_changes(sub, persist = True):
    for _ in range(2):
        change = sub["scheduled_change"]
        if not change or change["effective_at"] > clock.now_rfc3339():
            break
        if change["action"] == "resume":
            return _start_period(sub, change["effective_at"], "resume", store_kv_get("paddle", "mode_" + sub["id"]), persist)
        _stop_period(sub, change["action"], change["effective_at"], change["resume_at"], "next_billing_period", persist)
    # Bound catch-up to one renewal per access after a long simulated outage.
    if sub["status"] in ["active", "trialing"] and sub["next_billed_at"] and sub["next_billed_at"] <= clock.now_rfc3339():
        action = "activate" if sub["status"] == "trialing" else "renew"
        return _start_period(sub, sub["next_billed_at"], action, "start_new_billing_period", persist)
    return None

def _transition(req, action):
    sub, err = _subscription(req)
    if err:
        return err
    body = req.get("body") or {}
    status = sub["status"]
    if status == "canceled":
        return _invalid_subscription("Canceled subscriptions cannot change.")
    mode = body.get("on_resume", "start_new_billing_period")
    if mode not in ["continue_existing_billing_period", "start_new_billing_period"] or (status == "past_due" and mode == "continue_existing_billing_period"):
        return _invalid_subscription("Invalid on_resume for this subscription.")
    effective = body.get("effective_from")
    now = clock.now_rfc3339()
    change = sub["scheduled_change"]
    if action == "resume":
        if effective in [None, "immediately"]:
            if status != "paused":
                return _invalid_subscription("Only a paused subscription can resume immediately.")
            return _start_period(sub, now, "resume", mode) or _response(200, sub)
        stamp = _subscription_seconds(effective)
        if stamp == None or stamp <= clock.now_unix():
            return _invalid_subscription("Specify a future resume date.")
        resume = clock.unix_to_rfc3339(stamp)
        if status == "paused":
            _schedule(sub, "resume", resume, None, mode)
        elif change and change["action"] == "pause" and resume > change["effective_at"]:
            _schedule(sub, "pause", change["effective_at"], resume, mode)
        else:
            return _invalid_subscription("Set a resume date after a scheduled pause.")
    else:
        if effective == None:
            effective = "next_billing_period"
        if effective not in ["immediately", "next_billing_period"] or (status == "paused" and (action != "cancel" or effective != "immediately")):
            return _invalid_subscription("Paused subscriptions can only be canceled immediately.")
        when = now if effective == "immediately" else sub["next_billed_at"]
        resume = body.get("resume_at")
        if resume != None:
            stamp = _subscription_seconds(resume)
            if action != "pause" or stamp == None or clock.unix_to_rfc3339(stamp) <= when:
                return _invalid_subscription("Specify a resume date after the pause.")
            resume = clock.unix_to_rfc3339(stamp)
        if effective == "immediately":
            store_kv_set("paddle", "mode_" + sub["id"], mode)
            _stop_period(sub, action, now, resume, effective)
        else:
            _schedule(sub, action, when, resume, mode)
    return _response(200, sub)

def on_cancel_subscription(req):
    return _transition(req, "cancel")

def on_pause_subscription(req):
    return _transition(req, "pause")

def on_resume_subscription(req):
    return _transition(req, "resume")

def _hydrated_items(txn):
    return [dict(item, product = txn["details"]["line_items"][i]["product"]) for i, item in enumerate(txn["items"])]

def _preview_subscription(sub, immediate, extra, summary, pending = None):
    sub["immediate_transaction"] = _projected_transaction(immediate, sub["current_billing_period"]) if immediate else None
    sub["update_summary"] = summary
    return _projection(sub, ["next_transaction", "recurring_transaction_details"], extra, pending)

def _subscription_charge(req, preview):
    sub, err = _subscription(req)
    if err:
        return err
    body = req.get("body") or {}
    effective = body.get("effective_from")
    failure = body.get("on_payment_failure", "prevent_change")
    if sub["status"] not in ["active", "trialing"] or effective not in ["immediately", "next_billing_period"] or failure not in ["prevent_change", "apply_change"]:
        return _invalid_subscription("Supply a valid charge date and payment policy for a live subscription.")
    txn, err = _subscription_txn(sub, body.get("items"), preview, "subscription_charge")
    if err:
        return err
    items = _hydrated_items(txn)
    if any([i["price"].get("billing_cycle") for i in items]):
        return _invalid_subscription("Use only non-recurring prices for one-time charges.")
    immediate = effective == "immediately"
    if preview:
        return _preview_subscription(sub, txn if immediate else None, [] if immediate else items, None)
    if immediate:
        _settle(txn)
    else:
        queued = _pending(sub) + items
        if len(queued) + len(sub["items"]) > 100:
            return _invalid_subscription("Too many items on the next transaction.")
        store_kv_set("paddle", "charges_" + sub["id"], json.encode(queued))
    _save_subscription(sub, [{
        "action": "subscription_one_off_charge_applied", "effective_from": effective,
        "on_payment_failure": failure, "transaction_id": txn["id"] if immediate else None,
        "items": [{"price": i["price"], "quantity": i["quantity"]} for i in items],
    }])
    return _response(201, sub)

def on_create_subscription_charge(req):
    return _subscription_charge(req, False)

def on_preview_subscription_charge(req):
    return _subscription_charge(req, True)

def _change_subscription_fields(sub, body, details):
    for key in ["custom_data", "currency_code", "collection_mode", "billing_details", "customer_id", "address_id", "business_id"]:
        if key not in body or sub[key] == body[key]:
            continue
        value = body[key]
        old = sub[key]
        if key.endswith("_id"):
            if not _text(value) and not (key == "business_id" and value == None):
                return _invalid_subscription("Supply a valid " + key + ".")
            field = key[:-3]
            kind = "removed" if value == None else ("added" if old == None and field == "business" else "updated")
            related = _subscription_party(sub, field) if value == None else None
            sub[key] = value
            details.append({"action": "subscription_" + field + "_" + kind, field: related or _subscription_party(sub, field)})
        else:
            if key == "billing_details" and type(value) == "dict":
                merged = dict(old or {})
                merged.update(value)
                value = merged
            sub[key] = value
            field = "currency" if key == "currency_code" else key
            details.append({"action": "subscription_" + field + "_updated", key: value})
    if sub["collection_mode"] == "manual":
        sub["management_urls"]["update_payment_method"] = None
        if not _txn_period(_object(sub["billing_details"]).get("payment_terms")):
            return _invalid_subscription("Manual collection requires billing details and payment terms.")
    elif sub["collection_mode"] != "automatic" or sub["billing_details"] != None:
        return _invalid_subscription("Supply a valid collection mode and matching billing details.")
    else:
        sub["management_urls"]["update_payment_method"] = sub["management_urls"]["view_subscription"] + "/payment"
    if "scheduled_change" in body:
        if body["scheduled_change"] != None:
            return _invalid_subscription("Only a null scheduled_change is accepted.")
        if sub["scheduled_change"]:
            details.append({"action": "subscription_scheduled_change_removed", "scheduled_change": sub["scheduled_change"]})
            sub["scheduled_change"] = None
    if "discount" in body:
        discount = body["discount"]
        if sub["discount"]:
            details.append({"action": "subscription_discount_removed", "discount": _discount_history(sub["discount"])})
        sub["discount"] = None
        if discount != None:
            did = _object(discount).get("id")
            record = store_collection("discounts").get(did) if _text(did) else None
            if not record or discount.get("effective_from") not in ["immediately", "next_billing_period"]:
                return _invalid_subscription("Supply a discount ID and effective_from.")
            start = sub["next_billed_at"] if discount["effective_from"] == "next_billing_period" else clock.now_rfc3339()
            sub["discount"] = _subscription_discount(record, start)
            details.append({"action": "subscription_discount_added", "discount": _discount_history(sub["discount"])})
    return None

def _updated_items(sub, body, preview, details):
    old = {i["price"]["id"]: i for i in sub["items"]}
    items = body.get("items", sub["items"])
    if type(items) != "list" or not items or len(items) > 100:
        return None, _invalid_subscription("Supply between 1 and 100 subscription items.")
    requested = []
    for item in items:
        pid = _object(item).get("price_id")
        if _text(pid) and pid in old and "price" not in item:
            item = dict(old[pid], quantity = item.get("quantity", old[pid]["quantity"]))
        requested.append(item)
    txn, err = _subscription_txn(sub, requested, preview, "subscription_update")
    if err:
        return None, err
    if "items" not in body:
        return txn, None
    items = _hydrated_items(txn)
    if any([not i["price"].get("billing_cycle") for i in items]):
        return None, _invalid_subscription("Subscription items must use recurring prices.")
    cycle = items[0]["price"]["billing_cycle"]
    if cycle != sub["billing_cycle"]:
        if sub["status"] == "paused":
            return None, _invalid_subscription("Resume the subscription before changing its billing cycle.")
        sub["billing_cycle"] = cycle
        start = clock.now_rfc3339()
        _set_period(sub, {"starts_at": start, "ends_at": _subscription_end(start, cycle)})
        details.append({"action": "subscription_billing_cycle_updated", "billing_cycle": cycle, "current_billing_period": sub["current_billing_period"], "next_billed_at": sub["next_billed_at"]})
    fresh = []
    seen = []
    for item in items:
        pid = item["price"]["id"]
        if pid != None and pid in seen:
            return None, _invalid_subscription("A price can appear only once.")
        seen.append(pid)
        previous = old.pop(pid, None)
        current = _subscription_item(item, sub)
        if sub["status"] == "paused":
            current["status"] = "inactive"
        if previous:
            current.update({"created_at": previous["created_at"], "previously_billed_at": previous["previously_billed_at"]})
        fresh.append(current)
        delta = item["quantity"] - (previous["quantity"] if previous else 0)
        if delta:
            details.append({"action": "subscription_item_quantity_updated" if previous else "subscription_item_added", "price": item["price"], "quantity": item["quantity"], "update_summary": {"quantity_delta": delta}})
    for item in old.values():
        details.append({"action": "subscription_item_removed", "price": item["price"], "quantity": item["quantity"], "update_summary": {"quantity_delta": -item["quantity"]}})
    sub["items"] = fresh
    return txn, None

def _apply_credit(txn, credit):
    totals = txn["details"]["totals"]
    balance = int(totals["total"]) - credit
    totals.update({"credit": str(credit), "credit_to_balance": str(max(-balance, 0)), "grand_total": str(max(balance, 0)), "balance": str(max(balance, 0))})
    if "adjusted_totals" in txn["details"]:
        txn["details"]["adjusted_totals"] = _txn_adjusted(txn["currency_code"], max(balance, 0))

def _update_summary(sub, before, after, mode, period):
    totals = after["details"]["totals"]
    credit = 0
    if mode.startswith("prorated"):
        # Round each line to minor units using whole minutes of service.
        start = _subscription_seconds(period["starts_at"]) // 60
        end = _subscription_seconds(period["ends_at"]) // 60
        now = clock.now_unix() // 60
        length = max(end - start, 1)
        remaining = max(_subscription_seconds(sub["next_billed_at"]) // 60 - now, 0)
        credit = (int(before["details"]["totals"]["total"]) * max(end - now, 0) + length // 2) // length
        proration = {"rate": str(remaining / length), "billing_period": sub["current_billing_period"]}
        subtotal = 0
        discount = 0
        for i, line in enumerate(after["details"]["line_items"]):
            line["proration"] = proration
            after["items"][i]["proration"] = proration
            base = (int(line["totals"]["subtotal"]) * remaining + length // 2) // length
            reduction = (int(line["totals"]["discount"]) * remaining + length // 2) // length
            line["totals"] = _txn_totals(base, reduction)
            subtotal += base
            discount += reduction
        totals.update(_txn_totals(subtotal, discount))
    _apply_credit(after, credit)
    charge = int(totals["total"])
    currency = sub["currency_code"]
    return {
        "charge": {"amount": str(charge), "currency_code": currency},
        "credit": {"amount": str(credit), "currency_code": currency},
        "result": {"amount": str(max(charge - credit, credit - charge)), "currency_code": currency, "action": "charge" if charge >= credit else "credit"},
    }

def _deferred_updates(sub):
    return json.decode(store_kv_get("paddle", "updates_" + sub["id"]) or "[]")

def _include_updates(sub, txn, pending):
    updates = _deferred_updates(sub)
    if pending:
        updates.append(pending)
    if not updates:
        return
    totals = txn["details"]["totals"]
    credit = 0
    for update in updates:
        txn["items"].extend(update["items"])
        txn["details"]["line_items"].extend(update["details"]["line_items"])
        previous = update["details"]["totals"]
        credit += int(previous["credit"])
        for field in ["subtotal", "discount", "total"]:
            totals[field] = str(int(totals[field]) + int(previous[field]))
    _apply_credit(txn, credit)

def _update_subscription(req, preview):
    sub, err = _subscription(req)
    if err:
        return err
    body = req.get("body") or {}
    if not body or sub["status"] == "canceled" or (sub["status"] == "past_due" and body != {"scheduled_change": None}):
        return _invalid_subscription("Supply changes for an editable subscription.")
    mode = body.get("proration_billing_mode")
    failure = body.get("on_payment_failure", "prevent_change")
    priced = "items" in body or "next_billed_at" in body
    if (priced or mode != None) and mode not in ["prorated_immediately", "prorated_next_billing_period", "full_immediately", "full_next_billing_period", "do_not_bill"]:
        return _invalid_subscription("A valid proration_billing_mode is required.")
    if failure not in ["prevent_change", "apply_change"] or (priced and sub["status"] in ["trialing", "paused"] and mode != "do_not_bill"):
        return _invalid_subscription("Invalid billing policy for this subscription.")
    period = sub["current_billing_period"]
    bill = priced and mode != "do_not_bill"
    if bill:
        before, err = _subscription_txn(sub, sub["items"], True)
        if err:
            return err
    details = []
    err = _change_subscription_fields(sub, body, details)
    if err:
        return err
    sub["updated_at"] = clock.now_rfc3339()
    txn, err = _updated_items(sub, body, preview, details)
    if err:
        return err
    if "next_billed_at" in body:
        stamp = _subscription_seconds(body["next_billed_at"])
        if not period or stamp == None or stamp <= clock.now_unix():
            return _invalid_subscription("Supply a future billing date for a current billing period.")
        _set_period(sub, {"starts_at": period["starts_at"], "ends_at": clock.unix_to_rfc3339(stamp)})
        details.append({"action": "subscription_billing_date_updated", "next_billed_at": sub["next_billed_at"], "current_billing_period": sub["current_billing_period"]})
    if len(sub["items"]) + len(_pending(sub)) > 100:
        return _invalid_subscription("Too many items on the next transaction.")
    summary = _update_summary(sub, before, txn, mode, period) if bill else None
    immediate = txn if bill and mode.endswith("immediately") else None
    deferred = txn if bill and not immediate else None
    if preview:
        return _preview_subscription(sub, immediate, [], summary, deferred)
    if immediate:
        _settle(immediate)
    elif deferred:
        store_kv_set("paddle", "updates_" + sub["id"], json.encode(_deferred_updates(sub) + [deferred]))
    for detail in details:
        if detail["action"].startswith("subscription_item_"):
            detail["on_payment_failure"] = failure
        if detail["action"].startswith("subscription_item_") or detail["action"] == "subscription_billing_date_updated":
            detail.update({"transaction_id": immediate["id"] if immediate else None, "proration_billing_mode": mode})
    _save_subscription(sub, details)
    return _response(200, sub)

def on_update_subscription(req):
    return _update_subscription(req, False)

def on_preview_subscription_update(req):
    return _update_subscription(req, True)
