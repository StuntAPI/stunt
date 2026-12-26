_SCOPE = "https://www.googleapis.com/auth/androidpublisher"
_DAY = 86400
_ACK = "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED"

def _error(code, reason):
    return respond(code, {"error": {"code": code, "message": reason, "errors": [{"domain": "androidpublisher", "reason": reason, "message": reason}]}})

def _save(state):
    store_kv_set("publisher", state["package"], json.encode(state))

def _snapshot(package):
    return json_safe_decode(store_kv_get("publisher", package) or "null")

def _timestamp(value):
    return type(value) == "string" and clock.parse_rfc3339(value) != None

def _integer(value):
    return type(value) in ["int", "float"] and int(value) == value

def seed(req):
    if req["headers"].get("X-Stunt-Fixture") != "1":
        return _error(403, "forbidden")
    b = req["body"]
    if type(b) != "dict" or type(b.get("clientKey")) != "string" or type(b.get("products")) != "dict" or type(b.get("subscriptions")) != "dict" or type(b.get("voids")) != "list":
        return _error(400, "invalidSnapshot")
    if type(b.get("issuer", "")) != "string" or type(b.get("pendingReviews", {})) != "dict":
        return _error(400, "invalidSnapshot")
    for p in b["products"].values():
        if type(p) != "dict" or type(p.get("purchaseStateContext")) != "dict" or type(p.get("productLineItem")) != "list" or not p["productLineItem"]:
            return _error(400, "invalidProduct")
        state = p["purchaseStateContext"].get("purchaseState")
        if state not in ["PURCHASED", "CANCELLED", "PENDING"]:
            return _error(400, "invalidState")
        if state == "PURCHASED" and not p.get("orderId"):
            return _error(400, "invalidOrder")
        if p.get("orderId") and not _timestamp(p.get("purchaseCompletionTime")):
            return _error(400, "invalidTime")
        seen = {}
        for line in p["productLineItem"]:
            if type(line) != "dict" or type(line.get("productOfferDetails")) != "dict":
                return _error(400, "invalidLine")
            sku = line.get("productId")
            if type(sku) != "string" or not sku or sku in seen:
                return _error(400, "ambiguousProduct")
            offer = line["productOfferDetails"]
            qty = offer.get("quantity", 1)
            remaining = offer.get("refundableQuantity", qty)
            if not _integer(qty) or not _integer(remaining) or qty <= 0 or remaining < 0 or remaining > qty:
                return _error(400, "invalidQuantity")
            seen[sku] = True
    for s in b["subscriptions"].values():
        if type(s) != "dict" or type(s.get("lineItems")) != "list" or not s["lineItems"] or type(s.get("subscriptionState")) != "string":
            return _error(400, "invalidSubscription")
        pending = s["subscriptionState"] in ["SUBSCRIPTION_STATE_PENDING", "SUBSCRIPTION_STATE_PENDING_PURCHASE_CANCELED"]
        if not pending and not _timestamp(s.get("startTime")):
            return _error(400, "invalidTime")
        for line in s["lineItems"]:
            if type(line) != "dict" or type(line.get("productId")) != "string" or type(line.get("autoRenewingPlan", {})) != "dict":
                return _error(400, "invalidLine")
            if not pending and not _timestamp(line.get("expiryTime")):
                return _error(400, "invalidLine")
    for v in b["voids"]:
        if type(v) != "dict" or type(v.get("voidedTimeMillis")) != "string" or not v["voidedTimeMillis"].isdigit() or len(v["voidedTimeMillis"]) > 15:
            return _error(400, "invalidVoid")
    b["package"] = req.params["package"]
    b["issuer"] = b.get("issuer", "publisher@example.test")
    b["offset"] = 0
    b["queue"] = []
    b["sequence"] = 0
    b["orders"] = {}
    b["reviews"] = {}
    for tok, product in b["products"].items():
        if product.get("orderId"):
            _record_order(b, tok, product, False)
    for tok, sub in b["subscriptions"].items():
        _stamp(sub)
        if sub.get("startTime"):
            _record_order(b, tok, sub, True)
    for oid in b.get("pendingReviews", {}):
        if oid not in b["orders"]:
            return _error(400, "orderNotFound")
        b["orders"][oid]["state"] = "PENDING_REFUND"
    store_kv_set("issuers", b["issuer"], b["clientKey"])
    _save(b)
    return respond(200, {"packageName": b["package"]})

def _principal(assertion):
    if type(assertion) != "string":
        return False
    parts = assertion.split(".")
    if len(parts) != 3:
        return False
    h = json_safe_decode(crypto.base64url_decode(parts[0]) or "null")
    c = json_safe_decode(crypto.base64url_decode(parts[1]) or "null")
    if type(h) != "dict" or h.get("alg") != "RS256" or type(c) != "dict":
        return False
    if type(c.get("iss")) != "string" or c.get("aud") != "https://oauth2.googleapis.com/token" or c.get("scope") != _SCOPE:
        return False
    iat, exp = c.get("iat"), c.get("exp")
    if type(iat) != "int" or type(exp) != "int" or iat > clock.now_unix() or exp <= clock.now_unix() or exp - iat > 3600:
        return False
    key = store_kv_get("issuers", c["iss"])
    if key and crypto.rsa_verify(key, parts[0] + "." + parts[1], parts[2], encoding="base64url"):
        return crypto.sha256(key + c["iss"])
    return None

def token(req):
    body = req["body"] or {}
    principal = _principal(body.get("assertion"))
    if body.get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" or not principal:
        return respond(400, {"error": "invalid_grant"})
    return respond(200, {"access_token": identity_mint(principal, [_SCOPE]), "expires_in": 3600, "token_type": "Bearer"})

def _read(req):
    auth = req["headers"].get("Authorization", "")
    if not auth.startswith("Bearer ") or not identity_has_scope(auth[7:], _SCOPE):
        return None, _error(401, "authError")
    state = _snapshot(req.params["package"])
    if not state or identity_validate(auth[7:])["subject"] != crypto.sha256(state["clientKey"] + state["issuer"]):
        return None, _error(403, "permissionDenied")
    if profile_active() == "store-unavailable":
        return None, _error(503, "backendError")
    if profile_active() == "store-throttled":
        return None, _error(429, "rateLimitExceeded")
    if _tick(state):
        _save(state)
    return state, None

def _lookup(req, kind):
    state, err = _read(req)
    if err:
        return err
    item = state[kind].get(req["params"]["token"])
    if not item:
        return _error(404, "purchaseTokenNotFound")
    if kind == "subscriptions" and item["subscriptionState"] == "SUBSCRIPTION_STATE_EXPIRED" and max([_seconds(x["expiryTime"]) for x in item["lineItems"]]) < _now(state) - 60 * _DAY:
        return _error(410, "subscriptionPurchaseNoLongerAvailable")
    return respond(200, item)

def product(req):
    return _lookup(req, "products")

def subscription(req):
    return _lookup(req, "subscriptions")

def _action(req, kind):
    s, err = _read(req)
    if err:
        return None, None, None, err
    pair = req["params"]["action"].rsplit(":", 1)
    if len(pair) != 2 or pair[0] not in s[kind]:
        return None, None, None, _error(404, "purchaseTokenNotFound")
    return s, s[kind][pair[0]], pair[1], None

def _acknowledge(s, p):
    p["acknowledgementState"] = _ACK
    if "subscriptionState" in p:
        _stamp(p)
    _save(s)
    if profile_active() == "lost-ack":
        return _error(503, "backendError")
    return respond(204, None)

def product_action(req):
    s, p, action, err = _action(req, "products")
    if err:
        return err
    offers = {line["productId"]: line["productOfferDetails"] for line in p["productLineItem"]}
    offer = offers.get(req["params"]["sku"])
    if offer == None or action not in ["consume", "acknowledge"]:
        return _error(404, "productNotFound")
    if p["purchaseStateContext"].get("purchaseState") != "PURCHASED":
        return _error(400, "purchaseNotOwned")
    if action == "consume":
        if offer.get("consumptionState") == "CONSUMPTION_STATE_CONSUMED":
            return _error(400, "purchaseNotOwned")
        offer["consumptionState"] = "CONSUMPTION_STATE_CONSUMED"
    return _acknowledge(s, p)

def subscription_action(req):
    s, p, action, err = _action(req, "subscriptions")
    if err:
        return err
    if action != "acknowledge" or req["params"]["sku"] not in [line.get("productId") for line in p["lineItems"]]:
        return _error(404, "subscriptionNotFound")
    if p["subscriptionState"] not in ["SUBSCRIPTION_STATE_ACTIVE", "SUBSCRIPTION_STATE_IN_GRACE_PERIOD"]:
        return _error(400, "invalidState")
    return _acknowledge(s, p)

def _now(s):
    return clock.now_unix() + int(s["offset"])

def _seconds(timestamp):
    return clock.parse_rfc3339(timestamp)[0]

def _stamp(p):
    p.pop("etag", None)
    p["etag"] = crypto.sha256(json.encode(p))

def _notify(s, variant, detail):
    s["sequence"] += 1
    now = _now(s)
    data = {"version": "1.0", "packageName": s["package"], "eventTimeMillis": str(now * 1000), variant: detail}
    mid = str(int(crypto.sha256(json.encode([s["clientKey"], s["sequence"], data]))[:15], 16))
    msg = {"messageId": mid, "publishTime": clock.unix_to_rfc3339(now), "data": crypto.base64_encode(json.encode(data))}
    s["queue"].append({"id": mid, "payload": {"subscription": "projects/local/subscriptions/store", "message": msg}})

def _subscription_event(s, token, kind):
    _notify(s, "subscriptionNotification", {"version": "1.0", "notificationType": kind, "purchaseToken": token})

def delivery(req):
    if req.headers.get("X-Stunt-Fixture") != "1":
        return _error(403, "forbidden")
    s = _snapshot(req.params["package"])
    if not s or not s["queue"]:
        return respond(204, None)
    entry = s["queue"][0]
    body = req.body or {}
    if "status" not in body:
        return respond(200, entry)
    if body.get("id") != entry["id"]:
        return _error(409, "concurrentUpdate")
    if body["status"] in [200, 201, 202, 204]:
        s["queue"].pop(0)
        _save(s)
    return respond(204, None)

def _duration(value):
    if type(value) != "string" or not value.endswith("s"):
        return None
    parts = value[:-1].split(".")
    if len(parts) > 2 or not parts[0].isdigit() or len(parts[0]) > 12:
        return None
    fraction = 0
    if len(parts) == 2:
        if not parts[1].isdigit() or len(parts[1]) > 9:
            return None
        fraction = int((parts[1] + "000000000")[:9], 10)
    seconds = int(parts[0])
    if seconds > 315576000000 or (not seconds and not fraction):
        return None
    return seconds, fraction

def _defer(s, p, token, ctx):
    duration = _duration(ctx.get("deferDuration"))
    if not duration or not ctx.get("etag") or type(ctx.get("validateOnly", False)) != "bool":
        return _error(400, "invalidDeferral")
    details = []
    for line in p["lineItems"]:
        secs, nanos = clock.parse_rfc3339(line["expiryTime"])
        if secs + duration[0] >= 253402300800:
            return _error(400, "invalidDeferral")
        expiry = clock.unix_to_rfc3339(secs + duration[0], nanos + duration[1])
        details.append({"productId": line["productId"], "expiryTime": expiry})
        line["expiryTime"] = expiry
    if not ctx.get("validateOnly"):
        _stamp(p)
        _subscription_event(s, token, 9)
        _save(s)
    return respond(200, {"itemExpiryTimeDetails": details})

def _cancel(s, p, token, user):
    scheduled = False
    for line in p["lineItems"]:
        plan = line.get("autoRenewingPlan")
        if not plan:
            return _error(400, "invalidState")
        installments = plan.get("installmentDetails", {})
        if user and installments.get("remainingCommittedPaymentsCount", 0) > 0:
            installments["pendingCancellation"] = {}
            scheduled = True
        else:
            plan["autoRenewEnabled"] = False
            if installments:
                installments.pop("pendingCancellation", None)
                installments["remainingCommittedPaymentsCount"] = 0
    if not scheduled:
        p["subscriptionState"] = "SUBSCRIPTION_STATE_CANCELED"
        p["canceledStateContext"] = {"userInitiatedCancellation": {"cancelTime": clock.unix_to_rfc3339(_now(s))}} if user else {"developerInitiatedCancellation": {}}
    _subscription_event(s, token, 18 if scheduled else 3)
    return None

def _revoke(s, p, token, mode, sku=None):
    now = _now(s)
    affected = {}
    remaining = []
    for line in p["lineItems"]:
        if sku and line["productId"] != sku:
            remaining.append(line)
            continue
        oid = line.get("latestSuccessfulOrderId")
        if oid:
            affected.setdefault(oid, []).append(line["productId"])
        line["expiryTime"] = clock.unix_to_rfc3339(now)
        if "autoRenewingPlan" in line:
            line["autoRenewingPlan"]["autoRenewEnabled"] = False
    for oid in affected:
        _refund_order(s, oid, affected[oid], mode == "proratedRefund")
        if s["orders"][oid]["state"] == "REFUNDED":
            _void(s, token, oid)
    if remaining:
        p["lineItems"] = remaining
    else:
        p["subscriptionState"] = "SUBSCRIPTION_STATE_EXPIRED"
    _subscription_event(s, token, 12)

def change(req):
    s, p, action, err = _action(req, "subscriptions")
    if err:
        return err
    if p["subscriptionState"] not in ["SUBSCRIPTION_STATE_ACTIVE", "SUBSCRIPTION_STATE_IN_GRACE_PERIOD", "SUBSCRIPTION_STATE_CANCELED"]:
        return _error(400, "invalidState")
    token = req.params["action"].rsplit(":", 1)[0]
    field = {"cancel": "cancellationContext", "revoke": "revocationContext", "defer": "deferralContext"}.get(action)
    if not field:
        return _error(404, "unknownAction")
    ctx = (req.body or {}).get(field)
    if type(ctx) != "dict":
        return _error(400, "invalidArgument")
    if "etag" in ctx and ctx["etag"] != p["etag"]:
        return _error(409, "concurrentUpdate")
    if action == "defer":
        return _defer(s, p, token, ctx)
    if action == "cancel":
        if ctx.get("cancellationType") not in ["USER_REQUESTED_STOP_RENEWALS", "DEVELOPER_REQUESTED_STOP_PAYMENTS"]:
            return _error(400, "invalidCancellationType")
        err = _cancel(s, p, token, ctx["cancellationType"] == "USER_REQUESTED_STOP_RENEWALS")
        if err:
            return err
    else:
        modes = [k for k in ["fullRefund", "proratedRefund", "itemBasedRefund"] if k in ctx]
        if len(modes) != 1 or type(ctx[modes[0]]) != "dict":
            return _error(400, "invalidRevocation")
        sku = None
        if modes[0] == "itemBasedRefund":
            sku = ctx[modes[0]].get("productId")
            if sku not in [line["productId"] for line in p["lineItems"][1:]]:
                return _error(400, "invalidProductId")
        _revoke(s, p, token, modes[0], sku)
    _stamp(p)
    _save(s)
    return respond(200, {})

def _void(s, token, order):
    _notify(s, "voidedPurchaseNotification", {"purchaseToken": token, "orderId": order, "productType": 1 if token in s["subscriptions"] else 2, "refundType": 1})
    s["voids"].append({
        "purchaseTimeMillis": str(_seconds(s["orders"][order]["createTime"]) * 1000),
        "purchaseToken": token,
        "orderId": order,
        "voidedTimeMillis": str(_now(s) * 1000),
        "voidedSource": 1,
        "voidedReason": 0,
    })

def _void_time(item):
    return int(item["voidedTimeMillis"])

def voids(req):
    s, err = _read(req)
    if err:
        return err
    q = req["query"]
    # Carry the original window through retries even as the wall clock advances.
    now = _now(s) * 1000
    oldest = now - 30 * 86400000
    fields = [q.get("startIndex", "0"), q.get("startTime", str(oldest)), q.get("endTime", str(now + 999)), "1" if q.get("includeQuantityBasedPartialRefund") == "true" else "0", q.get("type", "0")]
    scope = crypto.sha256(json.encode([s["package"], s["clientKey"], s["voids"]]))
    if q.get("includeQuantityBasedPartialRefund", "false") not in ["true", "false"]:
        return _error(400, "invalidArgument")
    if "token" in q:
        fields = json_safe_decode(store_kv_get("pages", scope + q["token"]) or "null")
        if not fields:
            return _error(400, "invalidPage")
        if ("type" in q and q["type"] != fields[4]) or ("includeQuantityBasedPartialRefund" in q and (q["includeQuantityBasedPartialRefund"] == "true") != (fields[3] == "1")):
            return _error(400, "invalidPage")
    size = q.get("maxResults", "1000")
    if len(fields) != 5 or not size.isdigit() or len(size) > 4 or int(size) < 1 or int(size) > 1000:
        return _error(400, "invalidPage")
    for field in fields:
        if len(field) > 15 or not field.isdigit():
            return _error(400, "invalidPage")
    cursor, start, end, partial, kind = [int(x) for x in fields]
    if ("token" not in q and start < oldest) or end > now + 999 or start > end or kind > 1 or partial > 1:
        return _error(400, "invalidRange")
    items = []
    for v in s["voids"]:
        if not partial and "voidedQuantity" in v:
            continue
        if not kind and v.get("purchaseToken") in s["subscriptions"]:
            continue
        if start <= int(v["voidedTimeMillis"]) and int(v["voidedTimeMillis"]) <= end:
            items.append(v)
    items = sorted(items, key=_void_time)
    limit = cursor + int(size)
    result = {"voidedPurchases": items[cursor:limit]}
    if limit < len(items):
        page = json.encode([str(limit)] + fields[1:])
        token = crypto.sha256(scope + page)
        store_kv_set("pages", scope + token, page)
        result["tokenPagination"] = {"nextPageToken": token}
    return respond(200, result)

# The test catalog uses integer cents and tax-inclusive USD prices.
def _money(cents):
    return {"currencyCode": "USD", "units": str(cents // 100), "nanos": (cents % 100) * 10000000}

def _cents(money):
    return int(money["units"]) * 100 + int(money["nanos"]) // 10000000

def _record_order(s, token, p, subscription, start=None):
    rows = p["lineItems"] if subscription else p["productLineItem"]
    created = start or (p["startTime"] if subscription else p["purchaseCompletionTime"])
    refunded = 0
    for line in rows:
        oid = line.get("latestSuccessfulOrderId") if subscription else p["orderId"]
        if not oid:
            continue
        sku = line["productId"]
        price = {"premium": 999, "extra": 299, "gems": 199}.get(sku, 99)
        item = {"productId": sku, "productTitle": sku, "listingPrice": _money(price)}
        if subscription:
            details = dict(line.get("offerDetails", {}))
            details["servicePeriodStartTime"] = created
            details["servicePeriodEndTime"] = line["expiryTime"]
            item["subscriptionDetails"] = details
        else:
            offer = line["productOfferDetails"]
            qty = int(offer.get("quantity", 1))
            refunded += price * (qty - int(offer.get("refundableQuantity", qty)))
            item["oneTimePurchaseDetails"] = {"quantity": qty, "purchaseOptionId": offer.get("purchaseOptionId", "standard")}
            price *= qty
        item["total"] = _money(price)
        item["tax"] = _money(0)
        order = s["orders"].setdefault(oid, {
            "orderId": oid, "purchaseToken": token, "state": "PROCESSED",
            "createTime": created, "lastEventTime": created, "salesChannel": "IN_APP",
            "orderDetails": {"taxInclusive": True}, "lineItems": [],
            "total": _money(0), "tax": _money(0),
            "orderHistory": {"processedEvent": {"eventTime": created}},
        })
        order["lineItems"].append(item)
        order["total"] = _money(_cents(order["total"]) + price)
    if refunded:
        previous = 0
        for void in sorted(s["voids"], key=_void_time):
            if void.get("orderId") != oid:
                continue
            if "voidedQuantity" in void:
                amount = int(void["voidedQuantity"]) * _cents(order["lineItems"][0]["listingPrice"])
            else:
                amount = refunded - previous
            if amount > 0:
                stamp = _void_time(void)
                _record_refund(order, amount, clock.unix_to_rfc3339(stamp // 1000, (stamp % 1000) * 1000000))
                previous += amount
        if refunded > previous:
            _record_refund(order, refunded - previous, clock.unix_to_rfc3339(_now(s)))

def _refunded(order):
    history = order["orderHistory"]
    if "refundEvent" in history:
        return _cents(order["total"])
    amount = 0
    for event in history.get("partialRefundEvents", []):
        amount += _cents(event["refundDetails"]["total"])
    return amount

def _record_refund(order, amount, when):
    history = order["orderHistory"]
    details = {"total": _money(amount), "tax": _money(0)}
    if _refunded(order) + amount >= _cents(order["total"]):
        order["state"] = "REFUNDED"
        history["refundEvent"] = {"eventTime": when, "refundDetails": details}
    else:
        order["state"] = "PARTIALLY_REFUNDED"
        history.setdefault("partialRefundEvents", []).append({"createTime": when, "processTime": when, "state": "PROCESSED_SUCCESSFULLY", "refundDetails": details})
    order["lastEventTime"] = when

def _refund_order(s, oid, products=None, prorate=False):
    order = s["orders"][oid]
    unpaid = _cents(order["total"]) - _refunded(order)
    amount = 0
    for item in order["lineItems"]:
        if products != None and item["productId"] not in products:
            continue
        price = _cents(item["total"])
        if prorate:
            period = item["subscriptionDetails"]
            begin = _seconds(period["servicePeriodStartTime"])
            end = _seconds(period["servicePeriodEndTime"])
            price = price * max(0, end - _now(s)) // max(1, end - begin)
        amount += price
    if unpaid and amount:
        _record_refund(order, min(unpaid, amount), clock.unix_to_rfc3339(_now(s)))

def order(req):
    s, err = _read(req)
    if err:
        return err
    row = s["orders"].get(req.params["order"])
    return respond(200, row) if row else _error(404, "orderNotFound")

def batch(req):
    s, err = _read(req)
    if err:
        return err
    ids = req.query_values.get("orderIds", [])
    if not ids or len(ids) > 1000 or len({oid: True for oid in ids}) != len(ids):
        return _error(400, "invalidOrderIds")
    if any([oid not in s["orders"] for oid in ids]):
        return _error(404, "orderNotFound")
    return respond(200, {"orders": [s["orders"][oid] for oid in ids]})

def _review(s, oid, body):
    token = s.get("pendingReviews", {}).get(oid)
    if not token or token != body.get("pendingRefundToken") or oid in s["reviews"]:
        return _error(400, "invalidPendingRefundToken")
    if type(body.get("sampleContentProvided")) != "bool" or body.get("refundPreference") not in ["DECLINE", "APPROVE", "NEUTRAL"]:
        return _error(400, "invalidArgument")
    pct = body.get("consumptionPercentageMilliunits", 0)
    events = body.get("consumptionUsageEvents", [])
    if not _integer(pct) or pct < 0 or pct > 100000 or type(events) != "list" or len(events) > 1000:
        return _error(400, "invalidArgument")
    for event in events:
        if type(event) != "dict" or type(event.get("consumptionItemDescription", "")) != "string" or len(event.get("consumptionItemDescription", "")) > 5000:
            return _error(400, "invalidArgument")
    s["reviews"][oid] = body
    _save(s)
    return respond(204, None)

def _cancel_product(s, token):
    p = s["products"][token]
    p["purchaseStateContext"]["purchaseState"] = "CANCELLED"
    for line in p["productLineItem"]:
        line["productOfferDetails"]["refundableQuantity"] = 0
    _void(s, token, p["orderId"])

def refund(req):
    s, err = _read(req)
    if err:
        return err
    pair = req.params["action"].rsplit(":", 1)
    if len(pair) != 2 or pair[1] not in ["refund", "reviewrefund"]:
        return _error(404, "unknownAction")
    oid, action = pair
    row = s["orders"].get(oid)
    if not row:
        return _error(404, "orderNotFound")
    if action == "reviewrefund":
        return _review(s, oid, req.body or {})
    if row["state"] == "REFUNDED":
        return _error(400, "alreadyRefunded")
    if _seconds(row["createTime"]) < _now(s) - 1095 * _DAY or req.query.get("revoke", "false") not in ["true", "false"]:
        return _error(400, "invalidArgument")
    tok = row["purchaseToken"]
    _refund_order(s, oid)
    revoke = req.query.get("revoke") == "true"
    if tok in s["products"]:
        for line in s["products"][tok]["productLineItem"]:
            line["productOfferDetails"]["refundableQuantity"] = 0
        if revoke:
            _cancel_product(s, tok)
    elif revoke:
        sub = s["subscriptions"][tok]
        _void(s, tok, oid)
        sub["subscriptionState"] = "SUBSCRIPTION_STATE_EXPIRED"
        for line in sub["lineItems"]:
            line["expiryTime"] = clock.unix_to_rfc3339(_now(s))
            if "autoRenewingPlan" in line:
                line["autoRenewingPlan"]["autoRenewEnabled"] = False
        _stamp(sub)
        _subscription_event(s, tok, 12)
    _save(s)
    return respond(204, None)

def legacy(req):
    s, err = _read(req)
    if err:
        return err
    tok = req.params["token"]
    p = s["products"].get(tok)
    if not p:
        return _error(404, "purchaseTokenNotFound")
    for line in p["productLineItem"]:
        if line["productId"] == req.params["sku"]:
            offer = line["productOfferDetails"]
            state = p["purchaseStateContext"]["purchaseState"]
            result = {
                "kind": "androidpublisher#productPurchase", "purchaseToken": tok, "productId": line["productId"],
                "purchaseState": {"PURCHASED": 0, "CANCELLED": 1, "PENDING": 2}[state],
                "consumptionState": 1 if offer.get("consumptionState") == "CONSUMPTION_STATE_CONSUMED" else 0,
                "acknowledgementState": 1 if p.get("acknowledgementState") == _ACK else 0,
                "quantity": offer.get("quantity", 1), "refundableQuantity": offer.get("refundableQuantity", 1),
            }
            if "purchaseCompletionTime" in p:
                result["purchaseTimeMillis"] = str(_seconds(p["purchaseCompletionTime"]) * 1000)
            for k in ["orderId", "obfuscatedExternalAccountId", "obfuscatedExternalProfileId", "regionCode"]:
                if k in p:
                    result[k] = p[k]
            if "testPurchaseContext" in p:
                result["purchaseType"] = 0
            return respond(200, result)
    return _error(400, "purchaseTokenMismatch")

# Only paid time starts the acknowledgement deadline. Cancellation leaves
# access until the last paid line expires. Each renewal creates a new order.
def _tick(s):
    now = _now(s)
    changed = False
    for tok, p in s["products"].items():
        if p["purchaseStateContext"]["purchaseState"] == "PURCHASED" and p.get("acknowledgementState") != _ACK and now >= _seconds(p["purchaseCompletionTime"]) + 3 * _DAY:
            _refund_order(s, p["orderId"])
            _cancel_product(s, tok)
            changed = True
    for tok, p in s["subscriptions"].items():
        if p["subscriptionState"] not in ["SUBSCRIPTION_STATE_ACTIVE", "SUBSCRIPTION_STATE_CANCELED", "SUBSCRIPTION_STATE_IN_GRACE_PERIOD"]:
            continue
        end = max([_seconds(x["expiryTime"]) for x in p["lineItems"]])
        start = _seconds(p["startTime"])
        deadline = min(3 * _DAY, (end - start) // 2) if "prepaidPlan" in p["lineItems"][0] and end - start < 7 * _DAY else 3 * _DAY
        if p.get("acknowledgementState") != _ACK and now >= start + deadline:
            _revoke(s, p, tok, "fullRefund")
            _stamp(p)
            changed = True
            continue
        if now < end:
            continue
        for i in range(48):
            if now < end:
                break
            changed = True
            if p["subscriptionState"] == "SUBSCRIPTION_STATE_IN_GRACE_PERIOD":
                p["subscriptionState"] = "SUBSCRIPTION_STATE_ON_HOLD"
                _subscription_event(s, tok, 5)
                break
            lines = [x for x in p["lineItems"] if x.get("autoRenewingPlan", {}).get("autoRenewEnabled")]
            if not lines:
                p["subscriptionState"] = "SUBSCRIPTION_STATE_EXPIRED"
                _subscription_event(s, tok, 13)
                break
            p["lineItems"] = lines
            oid = tok + "." + str(end)
            begin = clock.unix_to_rfc3339(end)
            end += 30 * _DAY
            for line in lines:
                line["latestSuccessfulOrderId"] = oid
                line["expiryTime"] = clock.unix_to_rfc3339(end)
                plan = line["autoRenewingPlan"]
                installments = plan.get("installmentDetails", {})
                if installments.get("remainingCommittedPaymentsCount", 0) > 0:
                    installments["remainingCommittedPaymentsCount"] -= 1
                    if not installments["remainingCommittedPaymentsCount"] and "pendingCancellation" in installments:
                        plan["autoRenewEnabled"] = False
                        p["subscriptionState"] = "SUBSCRIPTION_STATE_CANCELED"
                        installments.pop("pendingCancellation")
            _record_order(s, tok, p, True, begin)
            _subscription_event(s, tok, 2)
            if p["subscriptionState"] == "SUBSCRIPTION_STATE_CANCELED":
                _subscription_event(s, tok, 3)
        _stamp(p)
    return changed

def advance(req):
    if req.headers.get("X-Stunt-Fixture") != "1":
        return _error(403, "forbidden")
    s = _snapshot(req.params["package"])
    seconds = (req.body or {}).get("seconds")
    if not s or not _integer(seconds) or seconds < 0 or seconds > 366 * _DAY:
        return _error(400, "invalidAdvance")
    s["offset"] += int(seconds)
    _tick(s)
    _save(s)
    return respond(200, {"time": clock.unix_to_rfc3339(_now(s))})
