def _customer(req):
    customer_id = req["params"]["customer_id"]
    customer = store_collection("customers").get(customer_id)
    if customer == None:
        return None, _error(404, "not_found", "Unknown customer.")
    return customer, None

def _owned(req, collection, param):
    customer, err = _customer(req)
    if err:
        return None, err
    doc = store_collection(collection).get(req["params"][param])
    if doc == None or doc.get("customer_id") != customer["id"]:
        return None, _error(404, "not_found", "Unknown resource.")
    return doc, None

def _list_active(req, collection, filters = None):
    err = _auth(req)
    if err:
        return err
    rows = store_collection(collection).list()
    for key, value in (filters or {}).items():
        rows = [row for row in rows if row.get(key) == value]
    query = req.get("query") or {}
    if not query.get("status"):
        rows = [row for row in rows if row.get("status") == "active"]
    return _list_data(req, rows)

def _email(value):
    if not _text(value) or len(value) > 320:
        return False
    parts = value.split("@")
    return len(parts) == 2 and len(parts[0]) > 0 and "." in parts[1] and not parts[1].startswith(".") and not parts[1].endswith(".")

def _validate_custom_data(value):
    return value == None or type(value) == "dict"

def _locale(value):
    if type(value) != "string" or len(value) < 2 or len(value) > 35:
        return False
    parts = value.split("-")
    if len(parts[0]) < 2 or len(parts[0]) > 3 or not parts[0].isalpha():
        return False
    for part in parts[1:]:
        if len(part) < 2 or len(part) > 8 or not part.isalnum():
            return False
    return True

def _paddle_id(value, prefix):
    if type(value) != "string" or len(value) != 30 or not value.startswith(prefix + "_"):
        return False
    suffix = value[len(prefix) + 1:]
    for i in range(len(suffix)):
        char = suffix[i]
        if char not in "abcdefghijklmnopqrstuvwxyz0123456789":
            return False
    return True

def _customer_fields(body, create):
    allowed = ["custom_data", "email", "locale", "name"]
    if not create:
        allowed.append("status")
    read_only = ["id", "import_meta"]
    for key in body:
        if key not in allowed and key not in read_only:
            return _error(400, "bad_request", "Unsupported customer field: " + key)
        if key in read_only:
            return _error(400, "bad_request", "Customer field is read-only: " + key)
    if create and not _email(body.get("email")):
        return _error(400, "bad_request", "Supply a valid email address.")
    if "email" in body and not _email(body.get("email")):
        return _error(400, "bad_request", "Supply a valid email address.")
    if "name" in body and body["name"] != None and (type(body["name"]) != "string" or len(body["name"].strip()) == 0 or len(body["name"]) > 1024):
        return _error(400, "bad_request", "Name must be a non-empty string or null.")
    if "locale" in body and not _locale(body["locale"]):
        return _error(400, "bad_request", "Locale must be a valid short language tag.")
    if "status" in body and body["status"] not in ["active", "archived"]:
        return _error(400, "bad_request", "Status must be active or archived.")
    if "custom_data" in body and not _validate_custom_data(body["custom_data"]):
        return _error(400, "bad_request", "custom_data must be an object or null.")
    return None

def on_list_customers(req):
    return _list_active(req, "customers")

def on_create_customer(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    err = _customer_fields(body, True)
    if err:
        return err
    customers = store_collection("customers")
    for existing in customers.list():
        if existing.get("email", "").lower() == body["email"].lower():
            return _error(409, "conflict", "A customer with this email already exists.")
    now = clock.now_rfc3339()
    doc = {
        "id": _id("ctm"), "email": body["email"], "name": body.get("name"),
        "marketing_consent": body.get("marketing_consent", False), "status": "active",
        "custom_data": body.get("custom_data"), "locale": body.get("locale", "en"),
        "created_at": now, "updated_at": now, "import_meta": None,
    }
    customers.insert(doc)
    _emit("customer.created", doc)
    return _reply(201, {"data": doc})

def on_get_customer(req):
    return _retrieve(req, "customers", "customer_id")

def on_update_customer(req):
    err = _auth(req)
    if err:
        return err
    customers = store_collection("customers")
    doc = customers.get(req["params"]["customer_id"])
    if doc == None:
        return _error(404, "not_found", "Unknown customer.")
    body = _object(req.get("body"))
    err = _customer_fields(body, False)
    if err:
        return err
    if len(body) == 0:
        return _error(400, "bad_request", "Supply at least one customer field to update.")
    if "email" in body:
        for existing in customers.list():
            if existing["id"] != doc["id"] and existing.get("email", "").lower() == body["email"].lower():
                return _error(409, "conflict", "A customer with this email already exists.")
    for key in body:
        if key not in ["id", "import_meta"]:
            doc[key] = body[key]
    doc["updated_at"] = clock.now_rfc3339()
    customers.update(doc["id"], doc)
    _emit("customer.updated", doc)
    return _reply(200, {"data": doc})

def _address_fields(body, create):
    allowed = ["city", "country_code", "custom_data", "description", "first_line", "postal_code", "region", "second_line"]
    if not create:
        allowed.append("status")
    for key in body:
        if key not in allowed:
            return _error(400, "bad_request", "Unsupported address field: " + key)
    if create and (type(body.get("country_code")) != "string" or len(body["country_code"]) != 2 or body["country_code"] != body["country_code"].upper()):
        return _error(400, "bad_request", "Supply a two-letter uppercase country_code.")
    if "country_code" in body and (type(body["country_code"]) != "string" or len(body["country_code"]) != 2 or body["country_code"] != body["country_code"].upper()):
        return _error(400, "bad_request", "country_code must be a two-letter uppercase code.")
    for key, limit in [("city", 200), ("region", 200), ("postal_code", 200), ("description", 1024), ("first_line", 1024), ("second_line", 1024)]:
        if key in body and body[key] != None and (type(body[key]) != "string" or len(body[key]) > limit):
            return _error(400, "bad_request", key + " must be a string within its length limit or null.")
    if "custom_data" in body and not _validate_custom_data(body["custom_data"]):
        return _error(400, "bad_request", "custom_data must be an object or null.")
    if "status" in body and body["status"] not in ["active", "archived"]:
        return _error(400, "bad_request", "Status must be active or archived.")
    return None

def on_list_addresses(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    return _list_active(req, "addresses", {"customer_id": customer["id"]})

def on_create_address(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    body = _object(req.get("body"))
    err = _address_fields(body, True)
    if err:
        return err
    now = clock.now_rfc3339()
    doc = {"id": _id("add"), "customer_id": customer["id"], "status": "active", "created_at": now, "updated_at": now, "import_meta": None}
    for key in ["city", "country_code", "custom_data", "description", "first_line", "postal_code", "region", "second_line"]:
        doc[key] = body.get(key)
    store_collection("addresses").insert(doc)
    _emit("address.created", doc)
    return _reply(201, {"data": doc})

def on_get_address(req):
    err = _auth(req)
    if err:
        return err
    doc, err = _owned(req, "addresses", "address_id")
    if err:
        return err
    return _reply(200, {"data": doc})

def on_update_address(req):
    err = _auth(req)
    if err:
        return err
    doc, err = _owned(req, "addresses", "address_id")
    if err:
        return err
    body = _object(req.get("body"))
    err = _address_fields(body, False)
    if err:
        return err
    if len(body) == 0:
        return _error(400, "bad_request", "Supply at least one address field to update.")
    for key in body:
        doc[key] = body[key]
    doc["updated_at"] = clock.now_rfc3339()
    store_collection("addresses").update(doc["id"], doc)
    _emit("address.updated", doc)
    return _reply(200, {"data": doc})

def on_generate_customer_auth_token(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    token = identity_mint(customer["id"], scopes=["customer"])
    return _reply(200, {"data": {"customer_auth_token": token, "expires_at": clock.unix_to_rfc3339(clock.now_unix() + 900)}})

def _business_fields(body, create):
    allowed = ["company_number", "contacts", "custom_data", "name", "tax_identifier"]
    if not create:
        allowed.append("status")
    for key in body:
        if key not in allowed:
            return _error(400, "bad_request", "Unsupported business field: " + key)
    if create and not _text(body.get("name")):
        return _error(400, "bad_request", "Supply a business name.")
    if "name" in body and (not _text(body["name"]) or len(body["name"]) > 1024):
        return _error(400, "bad_request", "Business name must be a non-empty string up to 1024 characters.")
    for key in ["company_number", "tax_identifier"]:
        if key in body and body[key] != None and (type(body[key]) != "string" or len(body[key]) > 1024):
            return _error(400, "bad_request", key + " must be a string up to 1024 characters or null.")
    if "custom_data" in body and not _validate_custom_data(body["custom_data"]):
        return _error(400, "bad_request", "custom_data must be an object or null.")
    if "status" in body and body["status"] not in ["active", "archived"]:
        return _error(400, "bad_request", "Status must be active or archived.")
    if "contacts" in body and body["contacts"] != None:
        if type(body["contacts"]) != "list" or len(body["contacts"]) > 100:
            return _error(400, "bad_request", "contacts must be a list with at most 100 entries or null.")
        unique = []
        for contact in body["contacts"]:
            if type(contact) != "dict" or not _text(contact.get("name")) or not _email(contact.get("email")):
                return _error(400, "bad_request", "Each contact must have a name and valid email.")
            if contact in unique:
                return _error(400, "bad_request", "contacts must not contain duplicate entries.")
            unique.append(contact)
    return None

def on_list_businesses(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    return _list_active(req, "businesses", {"customer_id": customer["id"]})

def on_create_business(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    body = _object(req.get("body"))
    err = _business_fields(body, True)
    if err:
        return err
    now = clock.now_rfc3339()
    doc = {"id": _id("biz"), "customer_id": customer["id"], "name": body["name"], "company_number": body.get("company_number"), "tax_identifier": body.get("tax_identifier"), "status": "active", "contacts": body.get("contacts"), "custom_data": body.get("custom_data"), "created_at": now, "updated_at": now, "import_meta": None}
    store_collection("businesses").insert(doc)
    _emit("business.created", doc)
    return _reply(201, {"data": doc})

def on_get_business(req):
    err = _auth(req)
    if err:
        return err
    doc, err = _owned(req, "businesses", "business_id")
    if err:
        return err
    return _reply(200, {"data": doc})

def on_update_business(req):
    err = _auth(req)
    if err:
        return err
    doc, err = _owned(req, "businesses", "business_id")
    if err:
        return err
    body = _object(req.get("body"))
    err = _business_fields(body, False)
    if err:
        return err
    if len(body) == 0:
        return _error(400, "bad_request", "Supply at least one business field to update.")
    for key in body:
        doc[key] = body[key]
    doc["updated_at"] = clock.now_rfc3339()
    store_collection("businesses").update(doc["id"], doc)
    _emit("business.updated", doc)
    return _reply(200, {"data": doc})

def on_list_credit_balances(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    return _list(req, "credit_balances", {"customer_id": customer["id"]})

def on_list_customer_payment_methods(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    return _list(req, "payment_methods", {"customer_id": customer["id"]})

def on_get_customer_payment_method(req):
    err = _auth(req)
    if err:
        return err
    doc, err = _owned(req, "payment_methods", "payment_method_id")
    if err:
        return err
    return _reply(200, {"data": doc})

def on_delete_customer_payment_method(req):
    err = _auth(req)
    if err:
        return err
    doc, err = _owned(req, "payment_methods", "payment_method_id")
    if err:
        return err
    store_collection("payment_methods").delete(doc["id"])
    _emit("payment_method.deleted", {"id": doc["id"], "customer_id": doc["customer_id"], "type": doc.get("type"), "address_id": doc.get("address_id")})
    return respond(204, None)

def on_create_customer_portal_session(req):
    err = _auth(req)
    if err:
        return err
    customer, err = _customer(req)
    if err:
        return err
    body = _object(req.get("body"))
    if len(body) > 0 and (len(body) != 1 or "subscription_ids" not in body):
        return _error(400, "bad_request", "Only subscription_ids is supported.")
    ids = body.get("subscription_ids", [])
    if type(ids) != "list" or len(ids) > 25:
        return _error(400, "bad_request", "subscription_ids must be a list of at most 25 IDs.")
    seen = {}
    subscriptions = []
    for sid in ids:
        if not _paddle_id(sid, "sub") or sid in seen:
            return _error(400, "bad_request", "subscription_ids must contain unique non-empty IDs.")
        seen[sid] = True
        subscriptions.append({"id": sid, "cancel_subscription": "https://paddle.test/portal/subscriptions/" + sid + "/cancel", "update_subscription_payment_method": "https://paddle.test/portal/subscriptions/" + sid + "/payment-method", "view_subscription": "https://paddle.test/portal/subscriptions/" + sid})
    portal_id = _id("cps")
    doc = {"id": portal_id, "customer_id": customer["id"], "urls": {"general": {"overview": "https://paddle.test/portal/" + portal_id}, "subscriptions": subscriptions}, "created_at": clock.now_rfc3339()}
    store_collection("portal_sessions").insert(doc)
    return _reply(201, {"data": doc})
