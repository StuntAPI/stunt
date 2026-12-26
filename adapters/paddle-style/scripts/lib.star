# Public simulator fixture. Never use as a real destination secret.
_SECRET = "pdl_ntfset_stunt_mock_0123456789abcdef0123456789abcdef"

def _id(prefix):
    n = str(store_kv_incr("paddle", prefix))
    return prefix + "_" + "0" * (26 - len(n)) + n

def _reply(status, payload):
    suffix = _id("req")[-12:]
    request_id = "00000000-0000-4000-8000-" + suffix
    payload.setdefault("meta", {})["request_id"] = request_id
    return respond(status, payload, {"Request-Id": request_id})

def _response(status, data):
    return _reply(status, {"data": data})

def _error(status, code, detail):
    return _reply(status, {
        "error": {"type": "request_error", "code": code, "detail": detail},
    })

def _auth(req):
    auth = (req.get("headers") or {}).get("Authorization") or ""
    prefix = "Bearer pdl_sdbx_apikey_"
    if not auth.startswith(prefix) or not auth[len(prefix):].strip():
        return _error(401, "invalid_token", "Provide a sandbox bearer token.")
    return None

def _retrieve(req, collection, param = "id"):
    err = _auth(req)
    if err:
        return err
    doc = store_collection(collection).get(req["params"][param])
    if doc == None:
        return _error(404, "not_found", "Unknown resource.")
    return _response(200, doc)

def _object(value):
    return value if type(value) == "dict" else {}

def _text(value):
    return type(value) == "string" and len(value.strip()) > 0

# Common list operations. Keep internal scope keys out of wire responses.
def _public_row(row):
    return {k: v for k, v in row.items() if not k.startswith("_") and not (k == "id" and "event_id" in row and "event_type" in row and "occurred_at" in row) and not (k == "notification_id" and "attempted_at" in row)}

def _list(req, collection, filters = None):
    err = _auth(req)
    if err:
        return err
    rows = store_collection(collection).list()
    for key, value in (filters or {}).items():
        rows = [r for r in rows if r.get(key) == value]
    return _list_data(req, rows)

def _list_data(req, rows):
    q = req.get("query") or {}
    size = q.get("per_page", "200" if req["path"] == "/notification-settings" else "50")
    if not size.isdigit() or len(size) > 3 or int(size) < 1 or int(size) > 200:
        return _error(400, "bad_request", "Invalid page size.")
    size = int(size)
    for k in ["id", "status", "email", "customer_id", "address_id", "business_id", "transaction_id", "subscription_id", "product_id", "price_id", "discount_id", "discount_group_id", "notification_setting_id", "event_type", "type", "origin", "collection_mode", "currency_code", "action", "code", "country_code", "recurring", "tax_category"]:
        if q.get(k):
            allowed = q[k].split(",")
            if k == "price_id" and req["path"] == "/subscriptions":
                rows = [r for r in rows if any([_object(i.get("price")).get("id") in allowed for i in r.get("items", [])])]
            elif k == "action" and req["path"].endswith("/history"):
                rows = [r for r in rows if _object(r.get("detail")).get("action") in allowed]
            elif k == "recurring":
                rows = [r for r in rows if ("true" if r.get("billing_cycle") else "false") in allowed]
            else:
                rows = [r for r in rows if str(r.get(k, "")) in allowed]
    if q.get("search"):
        terms = q["search"].lower()
        rows = [r for r in rows if terms in " ".join([str(r.get(k) or "") for k in ["id", "name", "email", "description", "code", "type"]]).lower()]
    order = q.get("order_by", "id[DESC]")
    if not order.endswith("[ASC]") and not order.endswith("[DESC]"):
        return _error(400, "bad_request", "Invalid ordering.")
    key = order.split("[")[0]
    rows = sorted(rows, key = lambda row: str(row.get(key) or ""), reverse = order.endswith("[DESC]"))
    if q.get("after"):
        ids = [r.get("id") or r.get("event_id") for r in rows]
        if q["after"] not in ids:
            return _error(400, "bad_request", "Unknown cursor.")
        rows = rows[ids.index(q["after"]) + 1:]
    page = [_public_row(r) for r in rows[:size]]
    more = len(rows) > size
    link = None
    if more:
        last = rows[size - 1]
        cursor = last.get("id") or last.get("event_id") or last.get("code")
        if cursor:
            search = ["after=" + cursor] + [k + "=" + q[k] for k in sorted(q.keys()) if k != "after"]
            link = "https://sandbox-api.paddle.com" + req["path"] + "?" + "&".join(search)
    return _reply(200, {"data": page, "meta": {"pagination": {"per_page": size, "next": link, "has_more": more, "estimated_total": len(rows)}}})

def _setting(key):
    raw = store_kv_get("paddle_settings", key)
    return json.decode(raw) if raw else {"default_url": None}

# The engine only sends to the operator-configured sink. API destinations
# model subscriptions and delivery logs, never outbound network addresses.
def _send_event(payload, secret):
    body = json.encode(payload)
    stamp = str(clock.now_unix())
    sig = crypto.hmac_sha256(secret, stamp + ":" + body)
    events_emit_raw(payload["event_type"], body, {"Paddle-Signature": "ts=" + stamp + ";h1=" + sig})
    return body

def _notify(event, setting, origin = "event"):
    now = clock.now_rfc3339()
    payload = dict(event)
    payload["notification_id"] = _id("ntf")
    nid = payload["notification_id"]
    _send_event(payload, setting["endpoint_secret_key"])
    store_collection("notifications").insert({
        "id": nid, "type": event["event_type"], "payload": payload,
        "status": "delivered", "origin": origin, "notification_setting_id": setting["id"],
        "occurred_at": event["occurred_at"], "delivered_at": now, "last_attempt_at": now,
        "replayed_at": now if origin == "replay" else None, "retry_at": None, "times_attempted": 1,
    })
    store_collection("notification_logs").insert({
        "id": _id("ntflog"), "notification_id": nid, "attempted_at": now,
        "response_code": 200, "response_content_type": "text/plain", "response_body": "OK",
    })
    return nid

def _emit(kind, data):
    event = {
        "event_id": _id("evt"), "event_type": kind, "occurred_at": clock.now_rfc3339(),
        "data": {k: v for k, v in data.items() if not k.startswith("_")},
    }
    store_collection("events").insert(dict(event, id = event["event_id"]))
    settings = store_collection("notification_settings").list()
    if not settings:
        _send_event(dict(event, notification_id = _id("ntf")), _SECRET)
    for setting in settings:
        if setting["active"] and setting["traffic_source"] != "simulation" and kind in [e["name"] for e in setting["subscribed_events"]]:
            _notify(event, setting)

# Subscription creation runs inside transaction completion. Calendar intervals
# clip to the last day of the target month, including February in leap years.
def _month_days(year, month):
    leap = year % 4 == 0 and (year % 100 != 0 or year % 400 == 0)
    return [31, 29 if leap else 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][month - 1]

def _subscription_seconds(stamp):
    if not _text(stamp) or len(stamp) < 20 or stamp[4] != "-" or stamp[7] != "-" or stamp[10] != "T" or stamp[13] != ":" or stamp[16] != ":":
        return None
    parts = [stamp[:4], stamp[5:7], stamp[8:10], stamp[11:13], stamp[14:16], stamp[17:19]]
    if not all([v.isdigit() for v in parts]):
        return None
    y, m, d, h, minute, sec = [int(v) for v in parts]
    if m < 1 or m > 12 or d < 1 or d > _month_days(y, m) or h > 23 or minute > 59 or sec > 59:
        return None
    zone = stamp[19:]
    if zone.startswith("."):
        stop = -1 if zone.endswith("Z") else -6
        if not zone[1:stop].isdigit():
            return None
        zone = zone[stop:]
    offset = 0
    if zone != "Z":
        if len(zone) != 6 or zone[0] not in ["+", "-"] or zone[3] != ":" or not zone[1:3].isdigit() or not zone[4:].isdigit():
            return None
        if int(zone[1:3]) > 23 or int(zone[4:]) > 59:
            return None
        offset = (int(zone[1:3]) * 60 + int(zone[4:])) * (1 if zone[0] == "+" else -1)
    prev = y - 1
    days = 365 * prev + prev // 4 - prev // 100 + prev // 400 - 719162 + d - 1
    for month in range(1, m):
        days += _month_days(y, month)
    return days * 86400 + (h * 60 + minute - offset) * 60 + sec

def _subscription_end(start, duration):
    n = int(duration["frequency"])
    interval = duration["interval"]
    if interval in ["day", "week"]:
        return clock.unix_to_rfc3339(_subscription_seconds(start) + n * (604800 if interval == "week" else 86400))
    index = int(start[5:7]) - 1 + n * (12 if interval == "year" else 1)
    y = int(start[:4]) + index // 12
    m = index % 12 + 1
    d = min(int(start[8:10]), _month_days(y, m))
    return str(y) + "-" + ("0" + str(m))[-2:] + "-" + ("0" + str(d))[-2:] + start[10:]

def _subscription_history(sub, details):
    group = _id("subhisgrp")
    for detail in details:
        store_collection("subscription_history").insert({
            "id": _id("subhis"), "group_id": group, "subscription_id": sub["id"],
            "occurred_at": sub["updated_at"], "source": "api",
            "actor": {"type": "api_key", "id": None}, "reason": None, "detail": detail,
        })

def _subscription_item(item, sub):
    price = item["price"]
    product = item.get("product") or price.get("product") or store_collection("products").get(price["product_id"])
    trial = sub["status"] == "trialing"
    return {
        "price": price, "quantity": item["quantity"], "product": product, "recurring": True,
        "status": "trialing" if trial else "active",
        "created_at": sub["updated_at"], "updated_at": sub["updated_at"],
        "previously_billed_at": None if trial else sub["updated_at"],
        "next_billed_at": sub["next_billed_at"],
        "trial_dates": sub["current_billing_period"] if trial else None,
    }

def _subscription_party(sub, field):
    key = sub[field + "_id"]
    collection = {"address": "addresses", "customer": "customers", "business": "businesses"}[field]
    return store_collection(collection).get(key) if key else None

def _subscription_discount(discount, start):
    return {"id": discount["id"], "type": "recurring" if discount.get("recur") else "one-off", "starts_at": start, "ends_at": None}

def _discount_history(discount):
    if not discount:
        return None
    obj = dict(discount)
    obj["discount"] = store_collection("discounts").get(obj.pop("id"))
    return obj

def _subscription_from_transaction(txn):
    if txn.get("subscription_id"):
        return txn["subscription_id"]
    recurring = [dict(item, product = txn["details"]["line_items"][i]["product"]) for i, item in enumerate(txn["items"]) if item["price"].get("billing_cycle")]
    if not recurring:
        return None
    now = clock.now_rfc3339()
    price = recurring[0]["price"]
    cycle = price["billing_cycle"]
    trial = price.get("trial_period")
    end = _subscription_end(now, trial or cycle)
    sid = _id("sub")
    portal = "https://portal.example.test/subscriptions/" + sid
    fields = ["customer_id", "address_id", "business_id", "currency_code", "collection_mode", "billing_details", "custom_data"]
    sub = {k: txn.get(k) for k in fields}
    discount = store_collection("discounts").get(txn["discount_id"]) if txn.get("discount_id") else None
    sub.update({
        "id": sid, "status": "trialing" if trial else "active",
        "created_at": now, "updated_at": now, "started_at": now, "first_billed_at": None if trial else now,
        "next_billed_at": end, "paused_at": None, "canceled_at": None, "scheduled_change": None,
        "billing_cycle": cycle, "current_billing_period": {"starts_at": now, "ends_at": end},
        "discount": _subscription_discount(discount, now) if discount and discount.get("recur") else None,
        "consent_requirements": [], "import_meta": None,
        "management_urls": {"view_subscription": portal, "cancel": portal + "/cancel", "update_payment_method": portal + "/payment" if sub["collection_mode"] == "automatic" else None},
    })
    sub["items"] = [_subscription_item(i, sub) for i in recurring]
    store_collection("subscriptions").insert(sub)
    detail = {k: sub[k] for k in ["status", "collection_mode", "billing_details", "currency_code", "current_billing_period", "billing_cycle", "custom_data"]}
    for party in ["customer", "address", "business"]:
        detail[party] = _subscription_party(sub, party)
    detail.update({
        "action": "subscription_created", "has_payment_method": sub["collection_mode"] == "automatic",
        "discount": _discount_history(sub["discount"]),
        "items": [{"price": i["price"], "quantity": i["quantity"]} for i in recurring],
    })
    _subscription_history(sub, [detail])
    created = dict(sub)
    created["transaction_id"] = txn["id"]
    _emit("subscription.created", created)
    _emit("subscription.trialing" if trial else "subscription.activated", sub)
    return sid
def _date_matches(q, field, stamp):
    for suffix in ["", "[GT]", "[GTE]", "[LT]", "[LTE]"]:
        value = q.get(field + suffix)
        if not value:
            continue
        if not stamp:
            return False
        expected = _subscription_seconds(value)
        actual = _subscription_seconds(stamp)
        if expected == None or actual == None:
            return False
        if not {"": actual == expected, "[GT]": actual > expected, "[GTE]": actual >= expected, "[LT]": actual < expected, "[LTE]": actual <= expected}[suffix]:
            return False
    return True

# Transactions and subscription-generated charges share catalog resolution,
# minor-unit calculations and the invoicing boundary.
_TXN_CURRENCIES = "USD EUR GBP JPY AUD CAD CHF HKD SGD SEK ARS BRL CLP CNY COP CZK DKK HUF ILS INR KRW MXN NOK NZD PEN PLN RUB THB TRY TWD UAH VND ZAR".split()

def _txn_quantity(value):
    return type(value) in ["int", "float"] and value >= 1 and value <= 999999999 and int(value) == value

def _txn_period(value):
    period = _object(value)
    return period.get("interval") in ["day", "week", "month", "year"] and _txn_quantity(period.get("frequency"))

def _txn_money(value):
    return _text(value) and len(value) <= 15 and value.isdigit()

def _txn_price(item, preview):
    price_id = item.get("price_id")
    price = _object(item.get("price"))
    if price_id != None:
        if not _text(price_id) or price:
            return None, None, _error(400, "bad_request", "Choose either price_id or an inline price.")
        price = store_collection("prices").get(price_id)
        if not price or price.get("status") != "active":
            return None, None, _error(400, "bad_request", "Unknown or archived price.")
    if not _text(price.get("description")) or price.get("tax_mode", "account_setting") not in ["internal", "external", "location", "account_setting"]:
        return None, None, _error(400, "bad_request", "Invalid price description or tax mode.")
    cycle = price.get("billing_cycle")
    trial = price.get("trial_period")
    if (cycle != None and not _txn_period(cycle)) or (trial != None and (not cycle or not _txn_period(trial))):
        return None, None, _error(400, "bad_request", "Invalid billing or trial period.")
    product = _object(item.get("product") or price.get("product"))
    pid = price.get("product_id")
    if not product and _text(pid):
        product = store_collection("products").get(pid)
    if not product or not _text(product.get("name")) or not _text(product.get("tax_category")) or product.get("status", "active") != "active":
        return None, None, _error(400, "bad_request", "Supply an active product or a product name and tax category.")
    now = clock.now_rfc3339()
    if not product.get("id"):
        product = dict(product)
        product.update({"id": None if preview else _id("pro"), "type": "custom", "status": "active", "created_at": now, "updated_at": now, "import_meta": None})
        for key in ["custom_data", "description", "image_url"]:
            product.setdefault(key, None)
    if not price.get("id"):
        price = dict(price)
        price.pop("product", None)
        price.update({"id": None if preview else _id("pri"), "product_id": product["id"], "type": "custom", "status": "active", "created_at": now, "updated_at": now, "import_meta": None})
        for key in ["billing_cycle", "trial_period", "name", "custom_data"]:
            price.setdefault(key, None)
        price.setdefault("tax_mode", "account_setting")
        price.setdefault("quantity", {"minimum": 1, "maximum": 100})
        price.setdefault("unit_price_overrides", [])
    return price, product, None

def _txn_discount(body):
    discount = body.get("discount")
    did = body.get("discount_id")
    if did != None:
        if discount != None or not _text(did):
            return None, _error(400, "bad_request", "Choose one discount.")
        discount = store_collection("discounts").get(did)
        if not discount or discount.get("status") != "active":
            return None, _error(400, "bad_request", "Unknown or inactive discount.")
    if discount == None:
        return {}, None
    d = _object(discount)
    amount = d.get("amount")
    kind = d.get("type")
    if not _text(d.get("description")) or not _text(amount) or kind not in ["percentage", "flat", "flat_per_seat"] or (d.get("restrict_to") != None and type(d.get("restrict_to")) != "list"):
        return None, _error(400, "bad_request", "Invalid discount.")
    parts = amount.split(".")
    if not _txn_money(parts[0]) or len(parts) > 2 or (len(parts) == 2 and (kind != "percentage" or not _txn_money(parts[1]) or len(parts[1]) > 2)):
        return None, _error(400, "bad_request", "Invalid discount amount.")
    value = int(parts[0])
    if kind == "percentage":
        value = value * 100 + (int((parts[1] + "00")[:2]) if len(parts) == 2 else 0)
    if value <= 0 or (kind == "percentage" and value > 10000):
        return None, _error(400, "bad_request", "Discount amount is out of range.")
    d = dict(d)
    d["_value"] = value
    return d, None

def _txn_totals(subtotal, discount):
    return {"subtotal": str(subtotal), "discount": str(discount), "tax": "0", "total": str(subtotal - discount)}

def _txn_adjusted(currency, total):
    return {"currency_code": currency, "subtotal": str(total), "tax": "0", "total": str(total), "grand_total": str(total), "grand_total_tax": "0", "fee": None, "earnings": None, "retained_fee": "0"}

def _txn_lines(body, preview, zero_total, country):
    items = body.get("items")
    if type(items) != "list" or not items or len(items) > 100:
        return None, None, _error(400, "bad_request", "Supply 1 to 100 transaction items.")
    discount, err = _txn_discount(body)
    if err:
        return None, None, err
    flat_remaining = discount.get("_value", 0)
    currency = body.get("currency_code")
    rows = []
    lines = []
    subtotal = 0
    savings = 0
    cycle = None
    for raw in items:
        item = _object(raw)
        qty = item.get("quantity")
        include = item.get("include_in_totals", True)
        if not _txn_quantity(qty) or type(include) != "bool" or (not preview and not include):
            return None, None, _error(400, "bad_request", "Invalid quantity or include_in_totals.")
        qty = int(qty)
        price, product, err = _txn_price(item, preview)
        if err:
            return None, None, err
        limits = _object(price.get("quantity"))
        low = limits.get("minimum", 1)
        high = limits.get("maximum", 999999999)
        if not _txn_quantity(low) or not _txn_quantity(high) or qty < low or qty > high:
            return None, None, _error(400, "bad_request", "Quantity outside the price range.")
        if price.get("billing_cycle"):
            if cycle and cycle != price["billing_cycle"]:
                return None, None, _error(400, "bad_request", "Recurring prices must share a billing interval.")
            cycle = price["billing_cycle"]
        unit = _object(price.get("unit_price"))
        overrides = price.get("unit_price_overrides", [])
        if type(overrides) != "list":
            return None, None, _error(400, "bad_request", "Invalid price overrides.")
        for override in overrides:
            countries = _object(override).get("country_codes")
            if type(countries) != "list":
                return None, None, _error(400, "bad_request", "Invalid price override.")
            if country and country in countries:
                unit = _object(override.get("unit_price"))
                break
        code = unit.get("currency_code")
        if code not in _TXN_CURRENCIES or not _txn_money(unit.get("amount")):
            return None, None, _error(400, "bad_request", "Expected an integer minor unit amount and currency code.")
        if currency != None and currency != code:
            return None, None, _error(400, "bad_request", "All prices must match the transaction currency.")
        currency = code
        amount = unit["amount"]
        if price.get("trial_period") and not body.get("ignore_trials"):
            amount = _object(price["trial_period"].get("unit_price")).get("amount", "0")
        if not _txn_money(amount):
            return None, None, _error(400, "bad_request", "Invalid trial amount.")
        amount = 0 if zero_total else int(amount)
        base = amount * qty
        reduction = 0
        restrict = discount.get("restrict_to")
        if discount and (not restrict or product.get("id") in restrict or price.get("id") in restrict):
            if discount.get("currency_code") and discount["currency_code"] != code:
                return None, None, _error(400, "bad_request", "Discount currency mismatch.")
            if discount["type"] == "percentage":
                reduction = (base * discount["_value"] + 5000) // 10000
            elif discount["type"] == "flat_per_seat":
                reduction = min(base, qty * discount["_value"])
            else:
                reduction = min(base, flat_remaining)
                if include:
                    flat_remaining -= reduction
        if include:
            subtotal += base
            savings += reduction
        row = {"price": price, "quantity": qty, "proration": None}
        line = {"product": product, "price_id": price.get("id"), "quantity": qty, "tax_rate": "0", "proration": None, "totals": _txn_totals(base, reduction), "unit_totals": _txn_totals(amount, reduction // qty)}
        if preview:
            row["include_in_totals"] = include
        else:
            line["id"] = _id("txnitm")
        rows.append(row)
        lines.append(line)
    total = subtotal - savings
    totals = _txn_totals(subtotal, savings)
    totals.update({"currency_code": currency, "grand_total": str(total), "grand_total_tax": "0", "credit": "0", "credit_to_balance": "0", "balance": str(total), "fee": None, "earnings": None})
    details = {"line_items": lines, "totals": totals, "tax_rates_used": []}
    if not preview:
        details.update({"adjusted_totals": _txn_adjusted(currency, total), "payout_totals": None, "adjusted_payout_totals": None})
    return rows, details, None

def _prepare_transaction(body, preview=False, previous=None, zero_total=False):
    old = previous or {}
    doc = {key: body.get(key, old.get(key)) for key in ["customer_id", "address_id", "business_id", "discount_id", "currency_code"]}
    if type(body.get("ignore_trials", False)) != "bool" or (body.get("custom_data") != None and type(body.get("custom_data")) != "dict"):
        return None, _error(400, "bad_request", "Invalid ignore_trials or custom_data.")
    location = _object(body.get("address"))
    if preview:
        if (body.get("address") != None and not _text(location.get("country_code"))) or (body.get("customer_ip_address") != None and not _text(body["customer_ip_address"])):
            return None, _error(400, "bad_request", "Invalid preview location.")
        if (location and body.get("customer_ip_address")) or ((location or body.get("customer_ip_address")) and (doc["address_id"] or doc["business_id"])):
            return None, _error(400, "bad_request", "Supply a single preview location.")
    for key, collection in [("customer_id", "customers"), ("address_id", "addresses"), ("business_id", "businesses")]:
        ref = doc[key]
        if ref == None:
            continue
        related = store_collection(collection).get(ref) if _text(ref) else None
        if not related or related.get("status") == "archived" or (key != "customer_id" and related.get("customer_id") != doc["customer_id"]):
            return None, _error(400, "bad_request", "Invalid " + key + " for this transaction.")
        if key == "address_id":
            location = related

    custom_discount = body.get("discount", old.get("_discount") if "discount_id" not in body else None)
    if "discount" in body and "discount_id" not in body:
        doc["discount_id"] = None
    if previous and "items" not in body and "discount_id" not in body and "discount" not in body and "currency_code" not in body and "address_id" not in body:
        rows, details = old["items"], old["details"]
    else:
        pricing = dict(body)
        pricing.update(doc)
        pricing["discount"] = custom_discount
        if previous and "items" not in body:
            pricing["items"] = [dict(row, product = old["details"]["line_items"][i]["product"]) for i, row in enumerate(old["items"])]
        rows, details, err = _txn_lines(pricing, preview, zero_total, location.get("country_code"))
        if err:
            return None, err
    doc.update({"items": rows, "details": details, "currency_code": details["totals"]["currency_code"]})
    if preview:
        doc.update({"address": body.get("address"), "customer_ip_address": body.get("customer_ip_address"), "ignore_trials": body.get("ignore_trials", False), "available_payment_methods": ["card"]})
        return doc, None

    if custom_discount:
        doc["_discount"] = custom_discount
    mode = body.get("collection_mode", old.get("collection_mode", "automatic"))
    billing = body.get("billing_details", old.get("billing_details"))
    if mode not in ["manual", "automatic"]:
        return None, _error(400, "bad_request", "Invalid collection mode.")
    if mode == "manual":
        if doc["currency_code"] not in ["USD", "EUR", "GBP"]:
            return None, _error(400, "bad_request", "Manual invoices require USD, EUR or GBP.")
        if type(billing) != "dict":
            return None, _error(400, "bad_request", "Manual collection requires billing details.")
        merged = dict(old.get("billing_details") or {})
        merged.update(billing)
        if not _txn_period(merged.get("payment_terms")) or type(merged.get("enable_checkout", False)) != "bool":
            return None, _error(400, "bad_request", "Invalid payment terms or checkout setting.")
        merged.setdefault("enable_checkout", False)
        merged.setdefault("purchase_order_number", None)
        merged.setdefault("additional_information", None)
        billing = merged
    elif body.get("billing_details") != None:
        return None, _error(400, "bad_request", "Billing details apply to manual collection only.")
    else:
        billing = None
    ready = bool(doc["customer_id"] and doc["address_id"])
    requested = body.get("status")
    if requested != None and (requested != "billed" or mode != "manual" or not ready):
        return None, _error(400, "bad_request", "Billing requires a manual transaction with a customer and address.")
    tid = old["id"] if previous else _id("txn")
    checkout = old.get("checkout")
    if not previous or "checkout" in body or "collection_mode" in body or "billing_details" in body:
        if body.get("checkout") != None and type(body["checkout"]) != "dict":
            return None, _error(400, "bad_request", "Invalid checkout settings.")
        url = _object(body.get("checkout")).get("url")
        if url == None:
            url = _setting("checkout-url").get("default_url")
        if url != None and (not _text(url) or not url.startswith("https://") or not url[8:].split("/")[0] or "#" in url or "_ptxn=" in url):
            return None, _error(400, "bad_request", "Expected an HTTPS checkout URL without a transaction ID or fragment.")
        checkout = {"url": url + ("&" if "?" in url else "?") + "_ptxn=" + tid} if url else None
    if mode == "manual" and not billing["enable_checkout"]:
        if _object(body.get("checkout")).get("url"):
            return None, _error(400, "bad_request", "Enable checkout before setting a manual payment link.")
        checkout = None
    now = clock.now_rfc3339()
    doc.update({
        "id": tid, "status": requested or ("ready" if ready else "draft"), "origin": old.get("origin", "api"),
        "collection_mode": mode, "billing_details": billing, "checkout": checkout,
        "billing_period": body.get("billing_period", old.get("billing_period")),
        "custom_data": body.get("custom_data", old.get("custom_data")),
        "created_at": old.get("created_at", now), "updated_at": now, "revised_at": None,
        "invoice_id": None, "invoice_number": None, "billed_at": None, "payments": [], "subscription_id": old.get("subscription_id"),
    })
    return doc, None

# A manual invoice starts the subscription when issued. Automatic checkout
# starts it only once the buyer pays.
def _save_transaction(doc, status="completed", save_method=False):
    txns = store_collection("transactions")
    previous = txns.get(doc["id"])
    prior = previous.get("status") if previous else None
    now = clock.now_rfc3339()
    doc.update({"status": status, "updated_at": now})
    if status in ["completed", "billed"]:
        if not doc.get("invoice_number"):
            doc["invoice_number"] = "INV-" + doc["id"][-10:]
            doc["billed_at"] = now
        if not doc.get("subscription_id") and (status == "billed" or doc["collection_mode"] == "automatic"):
            doc["subscription_id"] = _subscription_from_transaction(doc)
    if status == "completed":
        totals = doc["details"]["totals"]
        amount = totals["balance"]
        totals["balance"] = "0"
        if amount != "0":
            doc["payments"] = [{
                "payment_attempt_id": _id("payatt"), "status": "captured", "amount": amount,
                "created_at": now, "captured_at": now, "error_code": None,
                "payment_method_id": None, "stored_payment_method_id": None,
                "method_details": {"type": "card", "card": None},
            }]
            if save_method:
                method = {
                    "id": _id("paymtd"), "customer_id": doc["customer_id"], "address_id": doc["address_id"],
                    "type": "card", "card": {"type": "visa", "last4": "0000", "expiry_month": 12, "expiry_year": 2099},
                    "origin": "subscription_saved_during_purchase" if doc.get("subscription_id") else "saved_during_purchase",
                    "saved_at": now, "updated_at": now, "paypal": None, "south_korea_local_card": None, "underlying_details": None,
                }
                store_collection("payment_methods").insert(method)
                doc["payments"][0]["payment_method_id"] = method["id"]
                doc["payments"][0]["method_details"]["card"] = method["card"]
                _emit("payment_method.saved", method)
    if previous:
        txns.update(doc["id"], doc)
    else:
        txns.insert(doc)
        _emit("transaction.created", doc)
    if status != prior and status != "draft":
        _emit("transaction." + status, doc)
    elif previous:
        _emit("transaction.updated", doc)
    return doc

def _txn_pdf(req, folder, identifier):
    disposition = (req.get("query") or {}).get("disposition", "attachment")
    if disposition not in ["inline", "attachment"]:
        return _error(400, "bad_request", "Invalid PDF disposition.")
    return _response(200, {"url": "https://documents.example.test/" + folder + "/" + identifier + ".pdf?disposition=" + disposition + "&expires=" + str(clock.now_unix() + 3600)})
