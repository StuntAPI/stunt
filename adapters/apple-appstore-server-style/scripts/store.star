# A snapshot represents one synthetic customer. Signatures are created offline.
def seed(req):
    b = req["body"]
    if req["headers"].get("X-Stunt-Fixture") != "1":
        return respond(403, {})
    if type(b) != "dict" or type(b.get("clientKey")) != "string" or not b.get("bundleId") or b.get("environment") != "Sandbox":
        return respond(400, {})
    txs = b.get("transactions")
    if type(txs) != "dict" or not txs or type(b.get("latest")) != "dict" or (b["latest"] and "status" not in b["latest"]) or type(b.get("events")) != "list":
        return respond(400, {})
    for key, tx in txs.items():
        if type(tx) != "dict" or not tx.get("signedTransactionInfo"):
            return respond(400, {})
        claims = _tx(tx)
        if claims.get("transactionId") != key or claims.get("bundleId") != b["bundleId"] or claims.get("type") not in _TYPES or type(claims.get("purchaseDate")) != "int" or type(claims.get("signedDate")) != "int":
            return respond(400, {})
        if "customer" in b and b["customer"] != claims.get("appAccountToken"):
            return respond(400, {})
        b["customer"] = claims.get("appAccountToken")
        if claims.get("appTransactionId"):
            b["appTransactionId"] = claims["appTransactionId"]
    if type(b.get("chains", [])) != "list":
        return respond(400, {})
    for row in b.get("chains", []) + [b["latest"]]:
        if type(row) != "dict" or (row and (not _tx(row).get("subscriptionGroupIdentifier") or row.get("status") not in [1,2,3,4,5])):
            return respond(400, {})
    for event in b["events"]:
        if type(event) != "dict" or not _claims(event.get("signedPayload")).get("notificationUUID") or type(event.get("sendAttempts")) != "list" or not event["sendAttempts"] or type(event["sendAttempts"][0]) != "dict" or type(event["sendAttempts"][0].get("attemptDate")) not in ["int", "float"]:
            return respond(400, {})
        for attempt in event["sendAttempts"]:
            if type(attempt) != "dict":
                return respond(400, {})
    b["extensions"] = {}
    b["extensionDates"] = []
    b["deliveries"] = {}
    b["queue"] = []
    store_kv_set("apple", "snapshot", json.encode(b))
    return respond(200, {"transactions": len(txs)})

def _snapshot():
    return json_safe_decode(store_kv_get("apple", "snapshot") or "null")

def _authorized(req, state):
    auth = req["headers"].get("Authorization", "")
    if not state or not auth.startswith("Bearer "):
        return False
    parts = auth[7:].split(".")
    if len(parts) != 3:
        return False
    header = json_safe_decode(crypto.base64url_decode(parts[0]) or "null")
    claims = json_safe_decode(crypto.base64url_decode(parts[1]) or "null")
    if type(header) != "dict" or header.get("alg") != "ES256" or header.get("kid") != "local" or type(claims) != "dict":
        return False
    issued, expiry = claims.get("iat"), claims.get("exp")
    if type(issued) != "int" or type(expiry) != "int" or not (issued <= clock.now_unix() and clock.now_unix() < expiry and expiry - issued <= 3600):
        return False
    if claims.get("iss") != "local" or claims.get("aud") != "appstoreconnect-v1" or claims.get("bid") != state["bundleId"]:
        return False
    return crypto.ecdsa_verify_p256(state["clientKey"], parts[0] + "." + parts[1], parts[2], encoding="base64url")

def _read(req):
    state = _snapshot()
    if not _authorized(req, state):
        return None, respond(401, {})
    if profile_active() == "store-throttled":
        return None, respond(429, {"errorCode": 4290000, "errorMessage": "Rate limit exceeded."}, {"Retry-After": str((clock.now_unix() + 60) * 1000)})
    if profile_active() == "store-unavailable":
        return None, respond(500, {"errorCode": 5000001, "errorMessage": "Temporary server error."})
    if "id" in req["params"] and req["params"]["id"] not in state["transactions"]:
        if ("/history/" in req.path or "/subscriptions/" in req.path or "/refund/" in req.path) and req.params["id"] == state.get("appTransactionId"):
            return state, None
        return None, respond(404, {"errorCode": 4040010, "errorMessage": "Transaction id not found."})
    return state, None

def transaction(req):
    s, err = _read(req)
    if err:
        return err
    return respond(200, {"signedTransactionInfo": s["transactions"][req["params"]["id"]]["signedTransactionInfo"]})

def _claims(jws):
    parts = jws.split(".") if type(jws) == "string" else []
    decoded = json_safe_decode(crypto.base64url_decode(parts[1]) or "null") if len(parts) == 3 else None
    return decoded if type(decoded) == "dict" else {}

def _tx(row):
    return _claims(row.get("signedTransactionInfo"))

def status(req):
    s, err = _read(req)
    if err:
        return err
    wanted = req.query_values.get("status", [])
    if any([v not in ["1", "2", "3", "4", "5"] for v in wanted]):
        return respond(400, {"errorMessage": "Invalid status"})
    groups = {}
    for row in s.get("chains", [s["latest"]]):
        if row and (not wanted or str(int(row["status"])) in wanted):
            group = _tx(row)["subscriptionGroupIdentifier"]
            groups.setdefault(group, []).append(row)
    data = [{"subscriptionGroupIdentifier": k, "lastTransactions": groups[k]} for k in sorted(groups)]
    return respond(200, {"bundleId": s["bundleId"], "environment": s["environment"], "data": data})

# A revision marks the last returned modification, even on the final page.
# Bind it to the caller, resource and filters. Inserts before it cannot shift a page.
def _page(req, s, rows, result, field, cursor, descending=False):
    filters = {k: sorted(v) for k, v in req.query_values.items() if k != cursor}
    scope = crypto.sha256(json.encode([s["clientKey"], s["bundleId"], s.get("customer"), req.path, filters, req.body]))
    previous = []
    if cursor in req.query:
        raw = req.query[cursor]
        previous = json_safe_decode(store_kv_get("pages", scope + raw) or "null") if len(raw) == 64 else None
        if previous == None:
            return respond(400, {"errorMessage": "Invalid cursor"})
    keys = [k for k in sorted(rows.keys(), reverse=descending) if not previous or (k < tuple(previous) if descending else k > tuple(previous))]
    result[field] = [rows[k] for k in keys[:20]]
    result["hasMore"] = len(keys) > 20
    if cursor == "revision" or result["hasMore"]:
        last = json.encode(keys[min(20, len(keys))-1] if keys else previous)
        token = crypto.sha256(scope + last)
        store_kv_set("pages", scope + token, last)
        result[cursor] = token
    return respond(200, result)

_TYPES = {"Auto-Renewable Subscription": "AUTO_RENEWABLE", "Non-Renewing Subscription": "NON_RENEWABLE", "Consumable": "CONSUMABLE", "Non-Consumable": "NON_CONSUMABLE"}

def _transactions(req, refunded):
    s, err = _read(req)
    if err:
        return err
    q = req.query
    start, end = q.get("startDate", "0"), q.get("endDate", "999999999999999")
    if not start.isdigit() or not end.isdigit() or max(len(start), len(end)) > 15 or int(start) >= int(end):
        return respond(400, {"errorMessage": "Invalid date range"})
    if q.get("sort", "ASCENDING") not in ["ASCENDING", "DESCENDING"] or q.get("revoked", "true") not in ["true", "false"] or q.get("inAppOwnershipType") not in [None, "PURCHASED", "FAMILY_SHARED"]:
        return respond(400, {"errorMessage": "Invalid history filters"})
    if any([v not in _TYPES.values() for v in req.query_values.get("productType", [])]):
        return respond(400, {"errorMessage": "Invalid product type"})
    rows = {}
    for key, row in s["transactions"].items():
        tx = _tx(row)
        revoked = "revocationDate" in tx
        if (refunded and not row.get("refunded")) or ("revoked" in q and revoked != (q["revoked"] == "true")):
            continue
        if not (int(start) <= tx["purchaseDate"] and tx["purchaseDate"] < int(end)):
            continue
        values = {"productId": tx["productId"], "productType": _TYPES.get(tx["type"]), "subscriptionGroupIdentifier": tx.get("subscriptionGroupIdentifier"), "inAppOwnershipType": tx.get("inAppOwnershipType")}
        if any([k in q and v not in req.query_values[k] for k, v in values.items()]):
            continue
        rows[(int(tx["signedDate"]), key)] = row["signedTransactionInfo"]
    result = {} if refunded else {"bundleId": s["bundleId"], "environment": s["environment"]}
    return _page(req, s, rows, result, "signedTransactions", "revision", q.get("sort") == "DESCENDING")

def history(req):
    return _transactions(req, False)

def refunds(req):
    return _transactions(req, True)

def notifications(req):
    s, err = _read(req)
    if err:
        return err
    body = req["body"] or {}
    start, end = body.get("startDate"), body.get("endDate")
    if type(start) not in ["int", "float"] or type(end) not in ["int", "float"] or int(start) != start or int(end) != end or start >= end:
        return respond(400, {"errorMessage": "Invalid date range"})
    kind, subtype = body.get("notificationType"), body.get("notificationSubtype")
    failures = body.get("onlyFailures", False)
    tx = body.get("transactionId") or body.get("originalTransactionId")
    if type(failures) != "bool" or (subtype and not kind) or (tx and kind):
        return respond(400, {"errorMessage": "Invalid history filters"})
    rows = {}
    cutoff = (clock.now_unix() - 30 * 86400) * 1000
    for event in s["events"]:
        when = event["sendAttempts"][0]["attemptDate"]
        if when < max(start, cutoff) or when > end:
            continue
        if failures and any([a.get("sendAttemptResult") == "SUCCESS" for a in event["sendAttempts"]]):
            continue
        msg = _claims(event.get("signedPayload"))
        if (kind and msg.get("notificationType") != kind) or (subtype and msg.get("subtype") != subtype):
            continue
        if tx:
            purchase = _tx(msg.get("data", {}))
            if tx not in [purchase.get("transactionId"), purchase.get("originalTransactionId")]:
                continue
        rows[(int(when), msg["notificationUUID"])] = event
    return _page(req, s, rows, {}, "notificationHistory", "paginationToken")

def consumption(req):
    s, err = _read(req)
    if err:
        return err
    b = req["body"] or {}
    if b.get("customerConsented") != True:
        return respond(400, {"errorMessage": "Consent required"})
    status = b.get("deliveryStatus")
    if type(b.get("sampleContentProvided")) != "bool" or status not in ["DELIVERED", "UNDELIVERED_QUALITY_ISSUE", "UNDELIVERED_WRONG_ITEM", "UNDELIVERED_SERVER_OUTAGE", "UNDELIVERED_OTHER"]:
        return respond(400, {"errorMessage": "Missing sample flag or invalid delivery status"})
    preference = b.get("refundPreference")
    if preference not in [None, "GRANT_FULL", "GRANT_PRORATED", "DECLINE"]:
        return respond(400, {"errorMessage": "Invalid refund preference"})
    subscription = _tx(s["transactions"][req.params["id"]])["type"] == "Auto-Renewable Subscription"
    pct = b.get("consumptionPercentage")
    if "consumptionPercentage" in b:
        if subscription or type(pct) not in ["float", "int"] or int(pct) != pct or pct < 0 or pct > 100000:
            return respond(400, {"errorMessage": "Invalid consumption percentage"})
        if status != "DELIVERED" and pct != 0:
            return respond(400, {"errorMessage": "Undelivered content cannot be consumed"})
    if preference == "GRANT_PRORATED" and not subscription and pct in [None, 0, 100000]:
        return respond(400, {"errorMessage": "Proration needs partial consumption"})
    store_kv_set("consumption", req["params"]["id"], json.encode(b))
    return respond(202, None)

def legacy(req):
    body = req["body"] or {}
    if body.get("receipt-data") != "c3R1bnQ=":
        return respond(200, {"status": 21002})
    if req["path"] == "/verifyReceipt":
        return respond(200, {"status": 21007})
    if body.get("password") != "local":
        return respond(200, {"status": 21004})
    s = _snapshot()
    if not s:
        return respond(200, {"status": 21005})
    rows = []
    for row in s["transactions"].values():
        tx = _tx(row)
        item = {"product_id": tx["productId"], "transaction_id": tx["transactionId"], "original_transaction_id": tx["originalTransactionId"], "quantity": str(int(tx.get("quantity", 1)))}
        for source, field in [("purchaseDate", "purchase_date_ms"), ("originalPurchaseDate", "original_purchase_date_ms"), ("expiresDate", "expires_date_ms"), ("revocationDate", "cancellation_date_ms")]:
            if source in tx:
                item[field] = str(int(tx[source]))
        rows.append(item)
    latest = {}
    for item in rows:
        key = item["original_transaction_id"]
        if key not in latest or int(item["purchase_date_ms"]) > int(latest[key]["purchase_date_ms"]):
            latest[key] = item
    result = {"status": 0, "environment": "Sandbox", "receipt": {"bundle_id": s["bundleId"], "receipt_type": "ProductionSandbox", "in_app": rows}}
    if s["latest"]:
        result["latest_receipt_info"] = latest.values() if body.get("exclude-old-transactions") else rows
        result["latest_receipt"] = body["receipt-data"]
    return respond(200, result)

def test_notification(req):
    s, err = _read(req)
    if err:
        return err
    if s.get("authority"):
        token = _queue(s, {"notificationType": "TEST", "data": {"bundleId": s["bundleId"], "environment": "Sandbox"}})
        store_kv_set("apple", "snapshot", json.encode(s))
        return respond(200, {"testNotificationToken": token})
    if not s.get("tests"):
        return respond(404, {"errorCode": 4040007, "errorMessage": "No test notification available."})
    payload = s["tests"].pop(0)
    token = crypto.sha256(payload)
    s["deliveries"][token] = {"signedPayload": payload, "sendAttempts": []}
    s["queue"].append(token)
    store_kv_set("apple", "snapshot", json.encode(s))
    return respond(200, {"testNotificationToken": token})

def test_status(req):
    s, err = _read(req)
    if err:
        return err
    record = s["deliveries"].get(req.params["token"])
    if not record:
        return respond(404, {"errorMessage": "Test notification not found."})
    return respond(200, record)

# The sender reports the actual receiver status. Sandbox makes one attempt.
def delivery(req):
    if req.headers.get("X-Stunt-Fixture") != "1":
        return respond(403, {})
    s = _snapshot()
    if not s or not s["queue"]:
        return respond(204, None)
    token = s["queue"][0]
    record = s["deliveries"][token]
    body = req.body or {}
    if "status" not in body:
        return respond(200, {"id": token, "payload": {"signedPayload": record["signedPayload"]}})
    if body.get("id") != token:
        return respond(409, {})
    code = body["status"]
    if type(code) not in ["int", "float"] or int(code) != code:
        return respond(400, {})
    result = "SUCCESS" if code >= 200 and code <= 206 else ("NO_RESPONSE" if not code else "UNSUCCESSFUL_HTTP_RESPONSE_CODE")
    record["sendAttempts"].append({"attemptDate": clock.now_unix() * 1000, "sendAttemptResult": result})
    s["queue"].pop(0)
    s["events"].append(record)
    store_kv_set("apple", "snapshot", json.encode(s))
    return respond(204, None)

# Mutable sandbox snapshots contain a disposable test leaf, never the CA keys.
def _sign(s, payload):
    authority = s["authority"]
    data = crypto.base64url_encode(json.encode(authority["header"])) + "." + crypto.base64url_encode(json.encode(payload))
    return data + "." + crypto.ecdsa_sign_p256(authority["leaf"], data, encoding="base64url")

def _queue(s, msg):
    stamp = clock.now_unix() * 1000
    key = crypto.sha256(json.encode([s["clientKey"], stamp, len(s["deliveries"]), msg]))
    msg["notificationUUID"] = key[:8] + "-" + key[8:12] + "-4" + key[13:16] + "-a" + key[17:20] + "-" + key[20:32]
    msg["version"] = "2.0"
    msg["signedDate"] = stamp
    s["deliveries"][key] = {"signedPayload": _sign(s, msg), "sendAttempts": []}
    s["queue"].append(key)
    return key

def extend(req):
    s, err = _read(req)
    if err:
        return err
    b = req.body or {}
    days, reason, key = b.get("extendByDays"), b.get("extendReasonCode"), b.get("requestIdentifier")
    if type(days) not in ["int", "float"] or int(days) != days or days < 1 or days > 90 or reason not in [0, 1, 2, 3] or type(key) != "string" or not key or len(key) > 128:
        return respond(400, {"errorMessage": "Invalid extension request"})
    mass = req.method == "POST"
    previous = s["extensions"].get(key)
    if previous:
        if previous["body"] != b or previous["path"] != req.path:
            return respond(400, {"errorMessage": "Request identifier already used"})
        return respond(200, previous["response"])
    row = s["latest"]
    tx = _tx(row)
    if not s.get("authority") or not row:
        return respond(403, {"errorMessage": "Load a mutable sandbox subscription"})
    if mass:
        if b.get("productId") != tx["productId"] or type(b.get("storefrontCountryCodes", [])) != "list":
            return respond(400, {"errorMessage": "Invalid product or storefront list"})
    elif req.params["original"] != tx["originalTransactionId"]:
        return respond(404, {"errorMessage": "Original transaction not found"})
    now = clock.now_unix() * 1000
    dates = [d for d in s["extensionDates"] if d > now - 365 * 86400000]
    eligible = row["status"] == 1 and tx["expiresDate"] > now and tx.get("inAppOwnershipType") == "PURCHASED" and len(dates) < 2
    selected = not mass or not b.get("storefrontCountryCodes") or tx.get("storefront") in b["storefrontCountryCodes"]
    if not eligible and not mass:
        return respond(403, {"errorMessage": "Subscription ineligible for extension"})
    success = eligible and selected
    if success:
        renewal = _claims(row["signedRenewalInfo"])
        tx["expiresDate"] += int(days) * 86400000
        tx["signedDate"] = max(now, tx["signedDate"] + 1)
        renewal["renewalDate"] = tx["expiresDate"]
        renewal["signedDate"] = tx["signedDate"]
        row["signedTransactionInfo"] = _sign(s, tx)
        row["signedRenewalInfo"] = _sign(s, renewal)
        s["transactions"][tx["transactionId"]]["signedTransactionInfo"] = row["signedTransactionInfo"]
        s["extensionDates"] = dates + [now]
        data = {"bundleId": s["bundleId"], "environment": "Sandbox", "status": 1, "signedTransactionInfo": row["signedTransactionInfo"], "signedRenewalInfo": row["signedRenewalInfo"]}
        _queue(s, {"notificationType": "RENEWAL_EXTENDED", "data": data})
    status = {"complete": True, "completeDate": now, "succeededCount": 1 if success else 0, "failedCount": 0}
    if mass:
        summary = {"requestIdentifier": key, "bundleId": s["bundleId"], "environment": "Sandbox", "productId": tx["productId"], "succeededCount": status["succeededCount"], "failedCount": 0}
        if b.get("storefrontCountryCodes"):
            summary["storefrontCountryCodes"] = b["storefrontCountryCodes"]
        _queue(s, {"notificationType": "RENEWAL_EXTENSION", "subtype": "SUMMARY", "summary": summary})
        response = {"requestIdentifier": key}
    else:
        response = {"effectiveDate": tx["expiresDate"], "originalTransactionId": tx["originalTransactionId"], "webOrderLineItemId": tx["webOrderLineItemId"], "success": True}
    s["extensions"][key] = {"body": b, "path": req.path, "response": response, "status": status}
    store_kv_set("apple", "snapshot", json.encode(s))
    return respond(200, response)

def extension_status(req):
    s, err = _read(req)
    if err:
        return err
    entry = s["extensions"].get(req.params["request"])
    if not entry or entry["body"].get("productId") != req.params["product"]:
        return respond(404, {"errorMessage": "Request not found"})
    return respond(200, entry["status"])
