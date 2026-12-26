# A snapshot represents one synthetic customer. Signatures are created offline.
def seed(req):
    b = req["body"]
    if req["headers"].get("X-Stunt-Fixture") != "1":
        return respond(403, {})
    if not b or type(b.get("clientKey")) != "string" or not b.get("bundleId") or b.get("environment") != "Sandbox":
        return respond(400, {})
    txs = b.get("transactions")
    if type(txs) != "dict" or not txs or type(b.get("latest")) != "dict" or (b["latest"] and "status" not in b["latest"]) or type(b.get("events")) != "list":
        return respond(400, {})
    for tx in txs.values():
        if type(tx) != "dict" or not tx.get("signedTransactionInfo"):
            return respond(400, {})
    for event in b["events"]:
        if type(event) != "dict" or type(event.get("sendAttempts")) != "list" or not event["sendAttempts"] or type(event["sendAttempts"][0]) != "dict" or type(event["sendAttempts"][0].get("attemptDate")) not in ["int", "float"]:
            return respond(400, {})
        for attempt in event["sendAttempts"]:
            if type(attempt) != "dict":
                return respond(400, {})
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
        return None, respond(404, {"errorCode": 4040010, "errorMessage": "Transaction id not found."})
    return state, None

def transaction(req):
    s, err = _read(req)
    if err:
        return err
    return respond(200, {"signedTransactionInfo": s["transactions"][req["params"]["id"]]["signedTransactionInfo"]})

def status(req):
    s, err = _read(req)
    if err:
        return err
    result = {"bundleId": s["bundleId"], "environment": s["environment"], "data": []}
    wanted = req["query"].get("status")
    if s["latest"] and (not wanted or wanted == str(s["latest"]["status"])):
        result["data"].append({"subscriptionGroupIdentifier": "10", "lastTransactions": [s["latest"]]})
    return respond(200, result)

def _page(req, records, result, field, cursor):
    raw = req["query"].get(cursor, "0")
    if not raw.isdigit() or len(raw) > 8 or int(raw) > len(records):
        return respond(400, {"errorMessage": "Invalid cursor"})
    start = int(raw)
    end = min(start + 20, len(records))
    result[field] = records[start:end]
    result["hasMore"] = end < len(records)
    if cursor == "revision" or result["hasMore"]:
        result[cursor] = str(end)
    return respond(200, result)

def _transactions(req, refunded):
    s, err = _read(req)
    if err:
        return err
    records = [tx["signedTransactionInfo"] for tx in s["transactions"].values() if not refunded or tx.get("refunded")]
    result = {} if refunded else {"bundleId": s["bundleId"], "environment": s["environment"]}
    return _page(req, records, result, "signedTransactions", "revision")

def history(req):
    return _transactions(req, False)

def refunds(req):
    return _transactions(req, True)

# Fixture controls are trusted. Decode only for matching, and return the
# original signed bytes so the receiving client still verifies the signature.
def _matches(event, kind, subtype, failures):
    if failures and any([a.get("sendAttemptResult") == "SUCCESS" for a in event["sendAttempts"]]):
        return False
    if not kind:
        return True
    payload = event.get("signedPayload")
    parts = payload.split(".") if type(payload) == "string" else []
    if len(parts) != 3:
        return False
    msg = json_safe_decode(crypto.base64url_decode(parts[1]) or "null")
    return type(msg) == "dict" and msg.get("notificationType") == kind and (not subtype or msg.get("subtype") == subtype)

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
    events = []
    # Each snapshot represents one customer, including all their renewals.
    if not tx or (type(tx) == "string" and tx in s["transactions"]):
        for event in s["events"]:
            when = event["sendAttempts"][0]["attemptDate"]
            if start <= when and when <= end and _matches(event, kind, subtype, failures):
                events.append(event)
    return _page(req, events, {}, "notificationHistory", "paginationToken")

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
    pct = b.get("consumptionPercentage")
    if "consumptionPercentage" in b:
        if s["latest"] or type(pct) not in ["float", "int"] or int(pct) != pct or pct < 0 or pct > 100000:
            return respond(400, {"errorMessage": "Invalid consumption percentage"})
        if status != "DELIVERED" and pct != 0:
            return respond(400, {"errorMessage": "Undelivered content cannot be consumed"})
    if preference == "GRANT_PRORATED" and not s["latest"] and pct in [None, 0, 100000]:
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
    return respond(200, {"status": 0, "environment": "Sandbox", "receipt": {"bundle_id": s["bundleId"], "in_app": [{"product_id": "coins", "transaction_id": "2001", "original_transaction_id": "2001", "quantity": "1", "purchase_date_ms": "1700000000000"}]}})
