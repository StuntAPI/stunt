# The event and simulation catalogs share the same single-event names.
_ACTIONS = {
    "address": "created imported updated",
    "adjustment": "created updated",
    "api_key": "created expired expiring revoked updated",
    "api_key_exposure": "created",
    "business": "created imported updated",
    "client_token": "created revoked updated",
    "customer": "created imported updated",
    "discount": "created imported updated",
    "discount_group": "created updated",
    "payment_method": "saved deleted",
    "payout": "created paid",
    "price": "created imported updated",
    "product": "created imported updated",
    "report": "created updated",
    "subscription": "activated canceled created imported past_due paused resumed trialing updated",
    "transaction": "billed canceled completed created paid past_due payment_failed ready revised updated",
}
_SCENARIOS = {
    "subscription_creation": "transaction.created customer.created address.created transaction.updated transaction.ready transaction.updated transaction.paid subscription.created subscription.activated transaction.updated transaction.updated transaction.completed",
    "subscription_renewal": "subscription.updated transaction.created transaction.billed transaction.updated transaction.paid transaction.updated transaction.completed",
    "subscription_pause": "subscription.updated subscription.paused",
    "subscription_resume": "subscription.updated subscription.resumed transaction.created transaction.billed transaction.updated transaction.paid transaction.updated transaction.completed",
    "subscription_cancellation": "subscription.updated subscription.canceled",
}

def _event_types():
    result = {}
    for family, actions in _ACTIONS.items():
        group = family.replace("_", " ").title()
        for action in actions.split():
            name = family + "." + action
            result[name] = {"name": name, "group": group, "available_versions": [1], "description": group + " " + action.replace("_", " ") + "."}
    return result

def on_list_event_types(req):
    return _auth(req) or _response(200, _event_types().values())

def on_list_simulation_types(req):
    err = _auth(req)
    if err:
        return err
    rows = []
    for name, sequence in _SCENARIOS.items():
        label = name.replace("_", " ").capitalize()
        rows.append({"name": name, "label": label, "description": label + ".", "group": "Subscription", "type": "scenario", "events": sequence.split()})
    for name, meta in _event_types().items():
        rows.append({"name": name, "label": name, "group": meta["group"], "description": meta["description"], "type": "single_event", "events": [name]})
    return _response(200, rows)

def _invalid(detail):
    return _error(400, "bad_request", detail)

def _missing():
    return _error(404, "not_found", "Unknown resource.")

def _save_destination(req, create):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    settings = store_collection("notification_settings")
    if create:
        setting = {"active": True, "api_version": 1, "include_sensitive_fields": False, "traffic_source": "platform"}
    else:
        setting = settings.get(req["params"]["notification_setting_id"])
        if not setting:
            return _missing()
    for key in body:
        if key == "type" and create:
            continue
        if key not in ("description", "destination", "subscribed_events", "active", "api_version", "include_sensitive_fields", "traffic_source"):
            return _invalid("Unsupported notification setting field.")
    setting.update(body)
    description = setting.get("description")
    dest = setting.get("destination")
    if not _text(description) or len(description) > 256 or not _text(dest) or len(dest) > 2048 or len(dest.split()) != 1 or dest != dest.strip():
        return _invalid("Provide a short description and destination.")
    if setting.get("type") == "url":
        if not (dest.startswith("https://") or dest.startswith("http://")) or not dest.split("://")[1].split("/")[0]:
            return _invalid("Provide a webhook URL.")
    elif setting.get("type") == "email":
        if len(dest.split("@")) != 2 or not all(dest.split("@")) or "." not in dest.split("@")[1]:
            return _invalid("Provide an email address.")
    else:
        return _invalid("Choose a url or email destination.")
    if setting["traffic_source"] not in ("platform", "simulation", "all") or setting["api_version"] != 1:
        return _invalid("Use a supported traffic source and API version 1.")
    if type(setting["active"]) != "bool" or type(setting["include_sensitive_fields"]) != "bool":
        return _invalid("Use boolean flags.")
    if create or "subscribed_events" in body:
        names = body.get("subscribed_events")
        catalog = _event_types()
        if type(names) != "list" or len(names) > len(catalog) or any([not _text(n) or n not in catalog for n in names]):
            return _invalid("Supply an array of event names from /event-types.")
        if len({n: True for n in names}) != len(names):
            return _invalid("Remove duplicate subscribed events.")
        setting["subscribed_events"] = [catalog[n] for n in names]
    if create:
        setting["id"] = _id("ntfset")
        setting["endpoint_secret_key"] = "pdl_" + setting["id"] + "_" + _SECRET[-32:]
        settings.insert(setting)
    else:
        settings.update(setting["id"], setting)
    return _response(201 if create else 200, setting)

def on_create_notification_setting(req):
    return _save_destination(req, True)

def on_update_notification_setting(req):
    return _save_destination(req, False)

def on_get_notification_setting(req):
    return _retrieve(req, "notification_settings", "notification_setting_id")

def on_list_notification_settings(req):
    err = _auth(req)
    if err:
        return err
    query = req.get("query") or {}
    filters = {}
    if "active" in query:
        if query["active"] not in ("true", "false"):
            return _invalid("Use true or false for active.")
        filters["active"] = query["active"] == "true"
    if "traffic_source" in query:
        filters["traffic_source"] = query["traffic_source"]
    return _list(req, "notification_settings", filters)

def on_delete_notification_setting(req):
    err = _auth(req)
    if err:
        return err
    sid = req["params"]["notification_setting_id"]
    settings = store_collection("notification_settings")
    if not settings.get(sid):
        return _missing()
    settings.delete(sid)
    notifications = store_collection("notifications")
    logs = store_collection("notification_logs")
    removed = {row["id"]: True for row in notifications.list() if row["notification_setting_id"] == sid}
    for log in logs.list():
        if log["notification_id"] in removed:
            logs.delete(log["id"])
    for nid in removed:
        notifications.delete(nid)
    return respond(204)

def _history(req, collection):
    err = _auth(req)
    if err:
        return err
    q = req.get("query") or {}
    term = q.get("filter", "").lower()
    if term and len(term) < 3:
        return _invalid("Enter at least three characters for filter.")
    cutoff = clock.now_unix() - 90 * 86400
    start = _subscription_seconds(q["from"]) if "from" in q else cutoff
    end = _subscription_seconds(q["to"]) if "to" in q else clock.now_unix()
    if start == None or end == None:
        return _invalid("Provide RFC 3339 timestamps for from and to.")
    rows = []
    for row in store_collection(collection).list():
        occurred = _subscription_seconds(row["occurred_at"])
        if occurred < max(cutoff, start) or occurred > end:
            continue
        if term and term not in json.encode(row.get("payload", row)["data"]).lower():
            continue
        rows.append(row)
    return _list_data(req, rows)

def on_list_events(req):
    return _history(req, "events")

def on_list_notifications(req):
    return _history(req, "notifications")

def _notification(req):
    row = store_collection("notifications").get(req["params"]["notification_id"])
    if row and _subscription_seconds(row["occurred_at"]) >= clock.now_unix() - 90 * 86400:
        return row
    return None

def on_get_notification(req):
    err = _auth(req)
    if err:
        return err
    row = _notification(req)
    return _response(200, row) if row else _missing()

def on_list_notification_logs(req):
    err = _auth(req)
    if err:
        return err
    if not _notification(req):
        return _missing()
    return _list(req, "notification_logs", {"notification_id": req["params"]["notification_id"]})

def on_replay_notification(req):
    err = _auth(req)
    if err:
        return err
    notifications = store_collection("notifications")
    notification = _notification(req)
    if not notification:
        return _missing()
    setting = store_collection("notification_settings").get(notification["notification_setting_id"])
    if not setting or not setting["active"] or setting["traffic_source"] == "simulation":
        return _invalid("Activate the platform destination before replaying.")
    if notification["origin"] != "event" or notification["status"] not in ("delivered", "failed"):
        return _invalid("Replay an original delivered or failed notification.")
    nid = _notify(notification["payload"], setting, "replay")
    notification["replayed_at"] = clock.now_rfc3339()
    notifications.update(notification["id"], notification)
    return _response(202, {"notification_id": nid})

# Each options list starts with its default. Only the selected scenario has
# a non-null config, even when the caller uses all the defaults.
_CREATION_OPTIONS = {
    "customer_simulated_as": ["new", "existing_email_matched", "existing_details_prefilled"],
    "business_simulated_as": ["not_provided", "new", "existing_details_prefilled"],
    "discount_simulated_as": ["not_provided", "prefilled", "entered_by_customer"],
}
_CHANGE_OPTIONS = {"effective_from": ["immediately", "next_billing_period"], "has_past_due_transaction": [False, True]}
_PAYMENT_OPTIONS = {
    "payment_outcome": ["success", "failed", "recovered_existing_payment_method", "recovered_updated_payment_method"],
    "dunning_exhausted_action": [None, "subscription_paused", "subscription_canceled"],
}
_ENTITY_COLLECTIONS = {
    "customer_id": "customers", "business_id": "businesses", "address_id": "addresses",
    "transaction_id": "transactions", "discount_id": "discounts", "payment_method_id": "payment_methods",
    "subscription_id": "subscriptions",
}

def _scenario_config(name, raw):
    if type(raw) != "dict" or any([key not in _SCENARIOS or (key != name and raw[key] != None) for key in raw]):
        return None
    target = raw.get(name, {})
    if type(target) != "dict" or any([key not in ("entities", "options") for key in target]):
        return None
    valid = _PAYMENT_OPTIONS
    entities = {"subscription_id": None}
    if name == "subscription_creation":
        valid = _CREATION_OPTIONS
        entities = {key: None for key in _ENTITY_COLLECTIONS if key != "subscription_id"}
        entities["items"] = None
    elif name in ("subscription_pause", "subscription_cancellation"):
        valid = _CHANGE_OPTIONS
    options = {k: choices[0] for k, choices in valid.items()}
    given = target.get("options", {})
    if type(given) != "dict":
        return None
    for key, value in given.items():
        if key not in valid or value not in valid[key]:
            return None
        options[key] = value
    if options.get("payment_outcome") == "failed":
        options["dunning_exhausted_action"] = options["dunning_exhausted_action"] or "subscription_canceled"
    elif options.get("dunning_exhausted_action"):
        return None
    supplied = target.get("entities", {})
    if type(supplied) != "dict" or any([key not in entities for key in supplied]):
        return None
    entities.update(supplied)
    for key, value in entities.items():
        if value == None or key == "items":
            continue
        if not _text(value):
            return None
        row = store_collection(_ENTITY_COLLECTIONS[key]).get(value)
        if not row:
            return None
        if key in ("business_id", "address_id", "payment_method_id") and row["customer_id"] != entities["customer_id"]:
            return None
    items = entities.get("items")
    if items != None:
        if entities["transaction_id"] or type(items) != "list" or not items or len(items) > 100:
            return None
        recurring = False
        for item in items:
            if type(item) != "dict" or not _text(item.get("price_id")) or not _txn_quantity(item.get("quantity")):
                return None
            price = store_collection("prices").get(item["price_id"])
            if not price:
                return None
            if price.get("billing_cycle"):
                recurring = True
        if not recurring:
            return None
    config = {scenario: None for scenario in _SCENARIOS}
    config[name] = {"options": options, "entities": entities}
    return config

def _simulation_destination(sid):
    setting = store_collection("notification_settings").get(sid) if _text(sid) else None
    if setting and setting["active"] and setting["traffic_source"] in ("all", "simulation") and setting["type"] == "url":
        return setting
    return None

def _save_simulation(req, create):
    err = _auth(req)
    if err:
        return err
    simulations = store_collection("simulations")
    body = _object(req.get("body"))
    now = clock.now_rfc3339()
    if create:
        sim = {"created_at": now, "last_run_at": None, "status": "active", "config": None, "payload": None}
    else:
        sim = simulations.get(req["params"]["simulation_id"])
        if not sim:
            return _missing()
    name = body.get("type", sim.get("type"))
    if not _text(name) or (name not in _SCENARIOS and name not in _event_types()):
        return _invalid("Choose a type from /simulation-types.")
    specific = "config" if name in _SCENARIOS else "payload"
    for key in body:
        if key not in ("notification_setting_id", "name", "type", specific) and (create or key != "status"):
            return _invalid("Unsupported field for this simulation type.")
    if name != sim.get("type"):
        sim.update({"config": None, "payload": None})
    sim.update(body)
    if not _text(sim.get("name")) or sim["status"] not in ("active", "archived"):
        return _invalid("Provide a simulation name and supported status.")
    if not _simulation_destination(sim.get("notification_setting_id")):
        return _invalid("Choose an active URL destination enabled for simulation traffic.")
    if name in _SCENARIOS:
        if "config" in body or sim["config"] == None:
            sim["config"] = _scenario_config(name, body.get("config", {}))
            if not sim["config"]:
                return _invalid("Check scenario options, entity IDs and item prices.")
    elif sim["payload"] != None and type(sim["payload"]) != "dict":
        return _invalid("Use a JSON object for payload.")
    sim["updated_at"] = now
    if create:
        sim["id"] = _id("ntfsim")
        simulations.insert(sim)
    else:
        simulations.update(sim["id"], sim)
    return _response(201 if create else 200, sim)

def on_create_simulation(req):
    return _save_simulation(req, True)

def on_update_simulation(req):
    return _save_simulation(req, False)

def on_get_simulation(req):
    return _retrieve(req, "simulations", "simulation_id")

def on_list_simulations(req):
    return _list(req, "simulations")

def _sequence(sim):
    name = sim["type"]
    if not sim["config"]:
        return [name]
    options = sim["config"][name]["options"]
    events = _SCENARIOS[name].split()
    if name == "subscription_creation":
        if options["customer_simulated_as"] != "new":
            events.remove("customer.created")
        if options["business_simulated_as"] == "new":
            events.insert(events.index("address.created") + 1, "business.created")
        if options["discount_simulated_as"] == "entered_by_customer":
            events.insert(events.index("transaction.paid"), "transaction.updated")
    elif name in ("subscription_pause", "subscription_cancellation"):
        if options["effective_from"] == "next_billing_period":
            events.insert(0, "subscription.updated")
        if options["has_past_due_transaction"]:
            events.append("transaction.canceled")
    elif options["payment_outcome"] != "success":
        i = events.index("transaction.paid")
        events = events[:i] + ["transaction.payment_failed", "transaction.past_due", "subscription.past_due"]
        if options["payment_outcome"] == "failed":
            events.extend(["transaction.canceled", options["dunning_exhausted_action"].replace("_", ".")])
        else:
            if options["payment_outcome"] == "recovered_updated_payment_method":
                events.append("payment_method.saved")
            events.extend(["transaction.paid", "subscription.activated", "transaction.completed"])
    return events

_PREFIX = {
    "address": "add", "adjustment": "adj", "api_key": "apikey", "api_key_exposure": "apke",
    "business": "biz", "client_token": "ctkn", "customer": "ctm", "discount": "dsc",
    "discount_group": "dsg", "payment_method": "paymtd", "payout": "pay", "price": "pri",
    "product": "pro", "report": "rep", "subscription": "sub", "transaction": "txn",
}

def _simulated_data(sim, kind, resources):
    if sim["payload"] != None:
        return sim["payload"]
    family, action = kind.split(".")
    if family not in resources:
        resources[family] = {"id": _id(_PREFIX[family]), "created_at": clock.now_rfc3339()}
    row = resources[family]
    if family in ("subscription", "transaction", "address", "business", "payment_method"):
        if "customer" not in resources:
            resources["customer"] = {"id": row.get("customer_id") or _id("ctm"), "created_at": clock.now_rfc3339()}
        row["customer_id"] = resources["customer"]["id"]
    if family in ("subscription", "transaction"):
        row.setdefault("currency_code", "USD")
        row.setdefault("items", [])
        row.setdefault("status", "draft" if family == "transaction" else "active")
        if action not in ("created", "updated", "imported", "revised", "payment_failed"):
            row["status"] = "active" if action in ("activated", "resumed") else action
        if family == "transaction" and "subscription" in resources:
            row["subscription_id"] = resources["subscription"]["id"]
        if sim["config"]:
            entities = sim["config"][sim["type"]]["entities"]
            for field in ("address_id", "business_id", "discount_id", "items"):
                if entities.get(field):
                    row[field] = entities[field]
    elif family == "customer":
        row.setdefault("email", "sample-" + row["id"][-6:] + "@example.test")
        row.setdefault("status", "active")
    row["updated_at"] = clock.now_rfc3339()
    return row

def _simulation_event(run_id, setting, kind, data):
    now = clock.now_rfc3339()
    eid = _id("ntfsimevt")
    body = _send_event({"event_id": eid, "event_type": kind, "occurred_at": now, "data": data}, setting["endpoint_secret_key"])
    event = {
        "id": eid, "status": "success", "event_type": kind, "payload": data,
        "request": {"body": body}, "response": {"body": "OK", "status_code": 200},
        "created_at": now, "updated_at": now,
    }
    store_collection("simulation_events").insert(dict(event, _simulation_run_id = run_id))
    return event

def on_create_simulation_run(req):
    err = _auth(req)
    if err:
        return err
    simulations = store_collection("simulations")
    sim = simulations.get(req["params"]["simulation_id"])
    if not sim:
        return _missing()
    setting = _simulation_destination(sim["notification_setting_id"])
    if sim["status"] != "active" or not setting:
        return _invalid("Activate the simulation and its destination before running.")
    resources = {}
    if sim["config"]:
        for key, value in sim["config"][sim["type"]]["entities"].items():
            if value and key in _ENTITY_COLLECTIONS:
                row = store_collection(_ENTITY_COLLECTIONS[key]).get(value)
                if not row:
                    return _invalid("A configured simulation entity no longer exists.")
                resources[key[:-3]] = {k: v for k, v in row.items() if not k.startswith("_")}
    now = clock.now_rfc3339()
    run = {"id": _id("ntfsimrun"), "type": sim["type"], "created_at": now, "updated_at": now, "status": "completed"}
    for kind in _sequence(sim):
        _simulation_event(run["id"], setting, kind, _simulated_data(sim, kind, resources))
    store_collection("simulation_runs").insert(dict(run, _simulation_id = sim["id"]))
    sim.update({"last_run_at": now, "updated_at": now})
    simulations.update(sim["id"], sim)
    return _response(201, run)

def _run_history(req, events = False, single = False, replay = False):
    err = _auth(req)
    if err:
        return err
    params = req["params"]
    sim = store_collection("simulations").get(params["simulation_id"])
    if not sim:
        return _missing()
    runs = store_collection("simulation_runs")
    if events or single:
        run = runs.get(params["simulation_run_id"])
        if not run or run["_simulation_id"] != sim["id"]:
            return _missing()
    logs = store_collection("simulation_events")
    if events:
        if not single:
            return _list(req, "simulation_events", {"_simulation_run_id": run["id"]})
        event = logs.get(params["simulation_event_id"])
        if not event or event.pop("_simulation_run_id") != run["id"]:
            return _missing()
        if replay:
            setting = _simulation_destination(sim["notification_setting_id"])
            if not setting or sim["status"] != "active":
                return _invalid("Activate the simulation and destination before replaying.")
            return _response(202, _simulation_event(run["id"], setting, event["event_type"], event["payload"]))
        return _response(200, event)
    rows = [run] if single else [r for r in runs.list() if r["_simulation_id"] == sim["id"]]
    include = (req.get("query") or {}).get("include")
    if include and include != "events":
        return _invalid("Only events can be included.")
    grouped = {}
    if include:
        for log in logs.list():
            grouped.setdefault(log.pop("_simulation_run_id"), []).append(log)
    for row in rows:
        row.pop("_simulation_id")
        if include:
            row["events"] = grouped.get(row["id"], [])
    return _response(200, rows[0]) if single else _list_data(req, rows)

def on_list_simulation_runs(req):
    return _run_history(req)

def on_get_simulation_run(req):
    return _run_history(req, single = True)

def on_list_simulations_events(req):
    return _run_history(req, events = True)

def on_get_simulation_event(req):
    return _run_history(req, events = True, single = True)

def on_replay_simulation_run_event(req):
    return _run_history(req, events = True, single = True, replay = True)
