def on_get_transaction(req):
    return _retrieve(req, "transactions")

def on_create_transaction(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    items = body.get("items")
    if type(items) != "list" or len(items) != 1 or body.get("collection_mode", "automatic") != "automatic":
        return _error(400, "bad_request", "Expected one automatically collected item.")
    item = _object(items[0])
    qty = item.get("quantity")
    if type(qty) not in ["int", "float"] or qty < 1 or qty > 999999 or qty != int(qty):
        return _error(400, "bad_request", "Expected a positive integer quantity.")
    price = _object(item.get("price"))
    product = _object(price.get("product"))
    if not _text(price.get("description")) or not _text(product.get("name")) or not _text(product.get("tax_category")):
        return _error(400, "bad_request", "Supply a price description, product name and tax category.")
    if price.get("billing_cycle") != None or price.get("tax_mode") != "internal":
        return _error(400, "bad_request", "Only one-time tax-inclusive prices are supported.")
    unit = _object(price.get("unit_price"))
    amount = unit.get("amount")
    if not _text(amount) or len(amount) > 12 or not amount.isdigit() or int(amount) < 1:
        return _error(400, "bad_request", "Specify a positive amount in minor units.")
    currency = unit.get("currency_code")
    if not _text(currency) or len(currency) != 3 or not currency.isalpha() or currency != currency.upper():
        return _error(400, "bad_request", "Specify an uppercase three-letter currency code.")
    url = _object(body.get("checkout")).get("url")
    if not _text(url) or not url.startswith("https://") or not url[8:].split("/")[0] or "?" in url or "#" in url:
        return _error(400, "bad_request", "Supply an HTTPS checkout URL without a query or fragment.")
    custom = body.get("custom_data")
    if custom != None and type(custom) != "dict":
        return _error(400, "bad_request", "Expected a custom_data object.")

    tid = _id("txn")
    total = str(int(amount) * int(qty))
    now = clock.now_rfc3339()
    doc = {
        "id": tid,
        "status": "draft",
        "collection_mode": "automatic",
        "currency_code": currency,
        "custom_data": custom,
        "items": items,
        "checkout": {"url": url + "?_ptxn=" + tid},
        "details": {
            "totals": {"grand_total": total, "total": total, "currency_code": currency},
            "line_items": [{"id": _id("txnitm"), "quantity": int(qty), "totals": {"total": total}}],
        },
        "created_at": now,
        "updated_at": now,
    }
    store_collection("transactions").insert(doc)
    _emit("transaction.created", doc)
    return _response(201, doc)

# Simulator-only substitute for paying in Paddle.js.
def on_complete(req):
    err = _auth(req)
    if err:
        return err
    transactions = store_collection("transactions")
    doc = transactions.get(req["params"]["id"])
    if doc == None:
        return _error(404, "not_found", "Unknown transaction.")
    if doc["status"] == "draft":
        doc["status"] = "completed"
        doc["updated_at"] = clock.now_rfc3339()
        transactions.update(doc["id"], doc)
        _emit("transaction.completed", doc)
    return _response(200, doc)
