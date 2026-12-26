_SCOPE = "https://www.googleapis.com/auth/androidpublisher"
_PACKAGE = "test.example.store"
_ACK = "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED"

def _error(code, reason):
    return respond(code, {"error": {"code": code, "message": reason, "errors": [{"domain": "androidpublisher", "reason": reason, "message": reason}]}})

def _save(state):
    store_kv_set("publisher", _PACKAGE, json.encode(state))

def _snapshot():
    return json_safe_decode(store_kv_get("publisher", _PACKAGE) or "null")

def seed(req):
    if req["headers"].get("X-Stunt-Fixture") != "1" or req["params"]["package"] != _PACKAGE:
        return _error(403, "forbidden")
    b = req["body"]
    if not b or type(b.get("clientKey")) != "string" or type(b.get("products")) != "dict" or type(b.get("subscriptions")) != "dict" or type(b.get("voids")) != "list":
        return _error(400, "invalidSnapshot")
    for p in b["products"].values():
        if type(p) != "dict" or type(p.get("purchaseStateContext")) != "dict" or type(p.get("productLineItem")) != "list" or not p["productLineItem"]:
            return _error(400, "invalidProduct")
        seen = {}
        for line in p["productLineItem"]:
            if type(line) != "dict" or type(line.get("productOfferDetails")) != "dict":
                return _error(400, "invalidLine")
            sku = line.get("productId")
            if type(sku) != "string" or not sku or sku in seen:
                return _error(400, "ambiguousProduct")
            seen[sku] = True
    for s in b["subscriptions"].values():
        if type(s) != "dict" or type(s.get("lineItems")) != "list" or not s["lineItems"] or type(s.get("subscriptionState")) != "string":
            return _error(400, "invalidSubscription")
        for line in s["lineItems"]:
            if type(line) != "dict" or type(line.get("autoRenewingPlan", {})) != "dict":
                return _error(400, "invalidLine")
    for v in b["voids"]:
        if type(v) != "dict" or type(v.get("voidedTimeMillis")) != "string" or not v["voidedTimeMillis"].isdigit() or len(v["voidedTimeMillis"]) > 15:
            return _error(400, "invalidVoid")
    _save(b)
    return respond(200, {"packageName": _PACKAGE})

def _valid(state, assertion):
    if not state or type(assertion) != "string":
        return False
    parts = assertion.split(".")
    if len(parts) != 3:
        return False
    h = json_safe_decode(crypto.base64url_decode(parts[0]) or "null")
    c = json_safe_decode(crypto.base64url_decode(parts[1]) or "null")
    if type(h) != "dict" or h.get("alg") != "RS256" or type(c) != "dict":
        return False
    if c.get("iss") != "publisher@example.test" or c.get("aud") != "https://oauth2.googleapis.com/token" or c.get("scope") != _SCOPE:
        return False
    iat, exp = c.get("iat"), c.get("exp")
    if type(iat) != "int" or type(exp) != "int" or iat > clock.now_unix() or exp <= clock.now_unix() or exp - iat > 3600:
        return False
    return crypto.rsa_verify(state["clientKey"], parts[0] + "." + parts[1], parts[2], encoding="base64url")

def token(req):
    body = req["body"] or {}
    if body.get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" or not _valid(_snapshot(), body.get("assertion")):
        return respond(400, {"error": "invalid_grant"})
    return respond(200, {"access_token": identity_mint(_PACKAGE, [_SCOPE]), "expires_in": 3600, "token_type": "Bearer"})

def _read(req):
    auth = req["headers"].get("Authorization", "")
    if not auth.startswith("Bearer ") or not identity_has_scope(auth[7:], _SCOPE):
        return None, _error(401, "authError")
    state = _snapshot()
    if not state or req["params"]["package"] != _PACKAGE:
        return None, _error(403, "permissionDenied")
    if profile_active() == "store-unavailable":
        return None, _error(503, "backendError")
    return state, None

def _lookup(req, kind):
    state, err = _read(req)
    if err:
        return err
    item = state[kind].get(req["params"]["token"])
    if not item:
        return _error(404, "purchaseTokenNotFound")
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

def change(req):
    s, p, action, err = _action(req, "subscriptions")
    if err:
        return err
    body = req["body"] or {}
    if p["subscriptionState"] not in ["SUBSCRIPTION_STATE_ACTIVE", "SUBSCRIPTION_STATE_IN_GRACE_PERIOD", "SUBSCRIPTION_STATE_CANCELED"]:
        return _error(400, "invalidState")
    if action == "cancel":
        ctx = body.get("cancellationContext")
        if type(ctx) != "dict" or ctx.get("cancellationType") not in ["USER_REQUESTED_STOP_RENEWALS", "DEVELOPER_REQUESTED_STOP_PAYMENTS"]:
            return _error(400, "invalidCancellationType")
        p["subscriptionState"] = "SUBSCRIPTION_STATE_CANCELED"
    elif action == "revoke":
        ctx = body.get("revocationContext")
        if type(ctx) != "dict" or type(ctx.get("fullRefund")) != "dict":
            return _error(400, "fullRefundRequired")
        p["subscriptionState"] = "SUBSCRIPTION_STATE_EXPIRED"
        # Multiple add-ons may share one renewal order.
        token = req["params"]["action"].rsplit(":", 1)[0]
        orders = {}
        for line in p["lineItems"]:
            line["expiryTime"] = clock.now_rfc3339()
            oid = line.get("latestSuccessfulOrderId")
            if type(oid) == "string" and oid:
                orders[oid] = True
        for oid in orders:
            _void(s, token, oid)
    else:
        return _error(404, "unknownAction")
    for line in p["lineItems"]:
        if "autoRenewingPlan" in line:
            line["autoRenewingPlan"]["autoRenewEnabled"] = False
    _save(s)
    return respond(204, None)

def _void(s, token, order):
    s["voids"].append({
        "purchaseToken": token,
        "orderId": order,
        "voidedTimeMillis": str(clock.now_unix() * 1000),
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
    now = clock.now_unix() * 1000
    oldest = now - 30 * 86400000
    fields = [q.get("startIndex", "0"), q.get("startTime", str(oldest)), q.get("endTime", str(now + 999)), "1" if q.get("includeQuantityBasedPartialRefund") == "true" else "0", q.get("type", "0")]
    if "token" in q:
        fields = q["token"].split(".")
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
        result["tokenPagination"] = {"nextPageToken": ".".join([str(limit)] + fields[1:])}
    return respond(200, result)

def _order(s, order_id):
    for tok, p in s["products"].items():
        if p.get("orderId") == order_id:
            return tok, p
    return None, None

def order(req):
    s, err = _read(req)
    if err:
        return err
    oid = req["params"]["order"]
    tok, p = _order(s, oid)
    if not p:
        return _error(404, "orderNotFound")
    offers = [line["productOfferDetails"] for line in p["productLineItem"]]
    state = "PROCESSED"
    if all([x.get("refundableQuantity") == 0 for x in offers]):
        state = "REFUNDED"
    elif any([x.get("refundableQuantity") != x.get("quantity") for x in offers]):
        state = "PARTIALLY_REFUNDED"
    return respond(200, {"orderId": oid, "purchaseToken": tok, "state": state})

def refund(req):
    s, err = _read(req)
    if err:
        return err
    a = req["params"]["action"]
    if not a.endswith(":refund"):
        return _error(404, "unknownAction")
    tok, p = _order(s, a[:-7])
    if not p:
        return _error(404, "orderNotFound")
    offers = [line["productOfferDetails"] for line in p["productLineItem"]]
    if all([x.get("refundableQuantity") == 0 for x in offers]):
        return _error(400, "alreadyRefunded")
    for offer in offers:
        offer["refundableQuantity"] = 0
    if req["query"].get("revoke") == "true":
        p["purchaseStateContext"]["purchaseState"] = "CANCELLED"
        _void(s, tok, p["orderId"])
    _save(s)
    return respond(204, None)
