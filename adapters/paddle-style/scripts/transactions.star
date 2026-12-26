_TXN_PARTIES = {"customer": "customers", "address": "addresses", "business": "businesses", "discount": "discounts"}

def _transaction(req):
    err = _auth(req)
    if err:
        return None, err
    doc = store_collection("transactions").get(req["params"]["transaction_id"])
    if not doc:
        return None, _error(404, "not_found", "Unknown transaction.")
    return doc, None

def _transaction_view(req, doc):
    result = _public_row(doc)
    includes = (req.get("query") or {}).get("include", "").split(",")
    for field in includes:
        if field in _TXN_PARTIES:
            key = doc.get(field + "_id")
            value = store_collection(_TXN_PARTIES[field]).get(key) if key else None
            if field == "discount" and doc.get("_discount"):
                value = doc["_discount"]
            if field in doc.get("_revision", {}):
                value = dict(value or {})
                value.update(doc["_revision"][field])
            result[field] = value
        elif field == "available_payment_methods":
            result[field] = ["card"] if doc["collection_mode"] == "automatic" else ["wire_transfer"]
    if "adjustments" in includes or "adjustments_totals" in includes:
        adjustments = [a for a in store_collection("adjustments").list() if a["transaction_id"] == doc["id"]]
        if "adjustments" in includes:
            result["adjustments"] = adjustments
        if "adjustments_totals" in includes:
            amounts = {"refund": 0, "credit": 0, "chargeback": 0}
            total = 0
            for adjustment in adjustments:
                if adjustment["status"] == "approved":
                    amount = int(adjustment["totals"]["total"])
                    amounts[adjustment["action"]] += amount
                    total += amount
            result["adjustments_totals"] = {
                "currency_code": doc["currency_code"], "subtotal": str(total), "tax": "0", "total": str(total),
                "fee": "0", "earnings": str(total), "retained_fee": "0",
                "breakdown": {k: str(v) for k, v in amounts.items()},
            }
    return result

def _transaction_matches(doc, query):
    if query.get("invoice_number") and doc.get("invoice_number") not in query["invoice_number"].split(","):
        return False
    return all([_date_matches(query, field, doc.get(field)) for field in ["created_at", "updated_at", "billed_at"]])

def on_list_transactions(req):
    err = _auth(req)
    if err:
        return err
    query = req.get("query") or {}
    rows = store_collection("transactions").list()
    return _list_data(req, [_transaction_view(req, row) for row in rows if _transaction_matches(row, query)])

def on_get_transaction(req):
    doc, err = _transaction(req)
    return err or _response(200, _transaction_view(req, doc))

def _transaction_input(body, preview = False):
    # Hydrated subscription items are allowed inside the shared builder.
    # External clients supply only a price ID or an inline price.
    items = body.get("items")
    if "items" in body and type(items) != "list":
        return _error(400, "bad_request", "Expected a list of transaction items.")
    for raw in items or []:
        item = _object(raw)
        price = _object(item.get("price"))
        if "product" in item or "id" in price or "id" in _object(price.get("product")) or ("product" in price and "product_id" in price):
            return _error(400, "bad_request", "Expected a price ID or a new inline price.")
    if not preview and any([key in body for key in ["origin", "subscription_id", "ignore_trials", "details", "payments", "invoice_id", "invoice_number", "id"]]):
        return _error(400, "bad_request", "Cannot set generated transaction fields.")
    return None

def on_preview_transaction(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    err = _transaction_input(body, True)
    if err:
        return err
    doc, err = _prepare_transaction(body, preview = True)
    return err or _response(200, doc)

def on_create_transaction(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    err = _transaction_input(body)
    if err:
        return err
    doc, err = _prepare_transaction(body)
    if err:
        return err
    _save_transaction(doc, doc["status"])
    return _response(201, _transaction_view(req, doc))

def on_update_transaction(req):
    doc, err = _transaction(req)
    if err:
        return err
    body = _object(req.get("body"))
    if not body:
        return _error(400, "bad_request", "Expected a transaction update.")
    err = _transaction_input(body)
    if err:
        return err
    status = doc["status"]
    if body.get("status") == "canceled":
        if len(body) != 1 or status not in ["draft", "ready", "billed", "past_due"] or doc["origin"].startswith("subscription_") or (status == "past_due" and doc["collection_mode"] == "automatic"):
            return _error(400, "bad_request", "This transaction cannot be canceled with this request.")
        doc["checkout"] = None
        doc["status"] = "canceled"
    else:
        if status not in ["draft", "ready"]:
            return _error(400, "bad_request", "Only draft and ready transactions can be edited.")
        doc, err = _prepare_transaction(body, previous = doc)
        if err:
            return err
    _save_transaction(doc, doc["status"])
    return _response(200, _transaction_view(req, doc))

def on_revise_transaction(req):
    doc, err = _transaction(req)
    if err:
        return err
    if doc["status"] not in ["completed", "billed"] or doc.get("revised_at"):
        return _error(400, "bad_request", "Only an unrevised billed or completed transaction can be revised.")
    body = _object(req.get("body"))
    fields = {
        "customer": ["name"],
        "business": ["name", "tax_identifier"],
        "address": ["first_line", "second_line", "city", "region"],
    }
    if not body:
        return _error(400, "bad_request", "Expected revised customer, address or business details.")
    for party, values in body.items():
        if party not in fields or not _object(values):
            return _error(400, "bad_request", "Invalid invoice revision.")
        for key, value in values.items():
            if key not in fields[party] or (not _text(value) and not (key == "second_line" and value == None)):
                return _error(400, "bad_request", "Invalid revision field.")
    # Keep corrections local to this document. The original entities and
    # their other invoices must retain their own billing information.
    doc["_revision"] = body
    doc["revised_at"] = clock.now_rfc3339()
    doc["updated_at"] = doc["revised_at"]
    store_collection("transactions").update(doc["id"], doc)
    _emit("transaction.revised", _public_row(doc))
    return _response(200, _public_row(doc))

def on_get_transaction_invoice(req):
    doc, err = _transaction(req)
    if err:
        return err
    available = doc["status"] == "completed" or (doc["status"] == "billed" and doc["collection_mode"] == "manual")
    if not available or doc["details"]["totals"]["grand_total"] == "0":
        return _error(400, "bad_request", "No invoice is available for this transaction.")
    return _txn_pdf(req, "invoices", doc["id"])

# Stand in for a checkout payment or an offline invoice payment.
def on_complete(req):
    doc, err = _transaction(req)
    if err:
        return err
    if doc["status"] == "completed":
        return _response(200, _public_row(doc))
    valid = ["billed", "past_due"] if doc["collection_mode"] == "manual" else ["draft", "ready"]
    if doc["status"] not in valid:
        return _error(400, "bad_request", "Transaction cannot be completed.")
    options = _object(req.get("body"))
    save = options.get("save_payment_method", False)
    if type(save) != "bool" or any([key != "save_payment_method" for key in options]):
        return _error(400, "bad_request", "Only the boolean save_payment_method option is supported.")
    if save and (not doc.get("customer_id") or not doc.get("address_id") or doc["collection_mode"] != "automatic" or doc["details"]["totals"]["balance"] == "0"):
        return _error(400, "bad_request", "Saving requires an automatic payment with a customer and address.")
    _save_transaction(doc, save_method = save)
    return _response(200, _public_row(doc))
