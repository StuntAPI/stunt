
_PRODUCT_FIELDS = ["name", "description", "image_url", "tax_category", "custom_data", "type"]
_PRODUCT_UPDATE_FIELDS = _PRODUCT_FIELDS + ["status"]
_PRICE_FIELDS = ["description", "name", "billing_cycle", "trial_period", "tax_mode", "unit_price", "unit_price_overrides", "quantity", "custom_data", "type"]
_PRICE_UPDATE_FIELDS = _PRICE_FIELDS + ["status"]
_DISCOUNT_FIELDS = ["description", "enabled_for_checkout", "code", "type", "mode", "amount", "currency_code", "recur", "maximum_recurring_intervals", "usage_limit", "restrict_to", "expires_at", "custom_data", "discount_group_id"]
_DISCOUNT_UPDATE_FIELDS = _DISCOUNT_FIELDS + ["status"]

# Catalog records are persisted so later pricing previews and transaction creation
# observe the exact product, price, and discount revisions the client created.
def _copy_allowed(dst, src, fields):
    for key in fields:
        if key in src:
            dst[key] = src[key]
    return dst

def _now():
    return clock.now_rfc3339()

def _unknown_field(body, fields):
    for key in body:
        if key not in fields:
            return key
    return None

def _list_products(req):
    return _list(req, "products")

def _get_product(req):
    return _retrieve(req, "products", "product_id")

def _create_product(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    unknown = _unknown_field(body, _PRODUCT_FIELDS)
    if unknown != None:
        return _error(400, "bad_request", "Unknown product field: " + unknown)
    if not _text(body.get("name")) or not _text(body.get("tax_category")) or body.get("type", "standard") not in ["standard", "custom"]:
        return _error(400, "bad_request", "Supply a product name, tax_category, and supported type.")
    now = _now()
    doc = _copy_allowed({"id": _id("pro"), "type": "standard", "status": "active", "description": None, "image_url": None, "custom_data": None, "created_at": now, "updated_at": now, "import_meta": None}, body, _PRODUCT_FIELDS)
    store_collection("products").insert(doc)
    _emit("product.created", doc)
    return _response(201, doc)

def _update_product(req):
    err = _auth(req)
    if err:
        return err
    products = store_collection("products")
    doc = products.get(req["params"]["product_id"])
    if doc == None:
        return _error(404, "not_found", "Unknown product.")
    body = _object(req.get("body"))
    if not body:
        return _error(400, "bad_request", "Supply at least one product field to update.")
    unknown = _unknown_field(body, _PRODUCT_UPDATE_FIELDS)
    if unknown != None:
        return _error(400, "bad_request", "Unknown product field: " + unknown)
    if body.get("status") != None and body["status"] not in ["active", "archived"]:
        return _error(400, "bad_request", "Product status must be active or archived.")
    if body.get("type") != None and body["type"] not in ["standard", "custom"]:
        return _error(400, "bad_request", "Product type must be standard or custom.")
    _copy_allowed(doc, body, _PRODUCT_UPDATE_FIELDS)
    doc["updated_at"] = _now()
    products.update(doc["id"], doc)
    _emit("product.updated", doc)
    return _response(200, doc)

def _list_prices(req):
    return _list(req, "prices")

def _get_price(req):
    return _retrieve(req, "prices", "price_id")

def _valid_amount(value):
    if type(value) != "string" or not value.isdigit():
        return False
    return len(value) <= 12

def _valid_price(body, creating):
    if creating and (not _text(body.get("product_id")) or not _text(body.get("description"))):
        return "Supply a product_id and description."
    if body.get("type") != None and body["type"] not in ["standard", "custom"]:
        return "Price type must be standard or custom."
    product_id = body.get("product_id")
    if product_id != None and store_collection("products").get(product_id) == None:
        return "Unknown product_id."
    unit = body.get("unit_price")
    if creating and type(unit) != "dict":
        return "Supply a unit_price with amount and currency_code."
    if unit != None and (not _valid_amount(unit.get("amount")) or not _text(unit.get("currency_code"))):
        return "unit_price must have a non-negative integer amount and currency_code."
    if body.get("tax_mode") != None and body["tax_mode"] not in ["account_setting", "internal", "external", "location"]:
        return "Unsupported tax_mode."
    if body.get("status") != None and body["status"] not in ["active", "archived"]:
        return "Price status must be active or archived."
    quantity = body.get("quantity")
    if quantity != None:
        if type(quantity) != "dict":
            return "quantity must include minimum and maximum."
        low = quantity.get("minimum", 1)
        high = quantity.get("maximum", 999)
        if type(low) not in ["int", "float"] or type(high) not in ["int", "float"] or int(low) != low or int(high) != high or low < 1 or high < low:
            return "quantity must have positive ordered integer bounds."
    if body.get("unit_price_overrides") != None:
        if type(body["unit_price_overrides"]) != "list" or len(body["unit_price_overrides"]) > 250:
            return "unit_price_overrides must contain at most 250 entries."
        for override in body["unit_price_overrides"]:
            if type(override) != "dict" or type(override.get("unit_price")) != "dict" or not _valid_amount(override["unit_price"].get("amount")) or not _text(override["unit_price"].get("currency_code")) or type(override.get("country_codes")) != "list":
                return "Invalid unit price override."
    if body.get("billing_cycle") != None:
        cycle = body["billing_cycle"]
        if type(cycle) != "dict" or cycle.get("interval") not in ["day", "week", "month", "year"] or type(cycle.get("frequency")) not in ["int", "float"] or cycle["frequency"] < 1 or int(cycle["frequency"]) != cycle["frequency"]:
            return "billing_cycle needs a supported interval and positive frequency."
    return None

def _create_price(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    unknown = _unknown_field(body, _PRICE_FIELDS + ["product_id"])
    if unknown != None:
        return _error(400, "bad_request", "Unknown price field: " + unknown)
    problem = _valid_price(body, True)
    if problem:
        return _error(400, "bad_request", problem)
    now = _now()
    doc = _copy_allowed({"id": _id("pri"), "type": "standard", "status": "active", "name": None, "billing_cycle": None, "trial_period": None, "tax_mode": "account_setting", "custom_data": None, "created_at": now, "updated_at": now, "import_meta": None}, body, _PRICE_FIELDS + ["product_id"])
    if doc.get("quantity") == None:
        doc["quantity"] = {"minimum": 1, "maximum": 100}
    if doc.get("unit_price_overrides") == None:
        doc["unit_price_overrides"] = []
    store_collection("prices").insert(doc)
    _emit("price.created", doc)
    return _response(201, doc)

def _update_price(req):
    err = _auth(req)
    if err:
        return err
    prices = store_collection("prices")
    doc = prices.get(req["params"]["price_id"])
    if doc == None:
        return _error(404, "not_found", "Unknown price.")
    body = _object(req.get("body"))
    if not body:
        return _error(400, "bad_request", "Supply at least one price field to update.")
    unknown = _unknown_field(body, _PRICE_UPDATE_FIELDS)
    if unknown != None:
        return _error(400, "bad_request", "Unknown price field: " + unknown)
    problem = _valid_price(body, False)
    if problem:
        return _error(400, "bad_request", problem)
    _copy_allowed(doc, body, _PRICE_UPDATE_FIELDS)
    doc["updated_at"] = _now()
    prices.update(doc["id"], doc)
    _emit("price.updated", doc)
    return _response(200, doc)

def _list_discount_groups(req):
    return _list(req, "discount_groups")

def _get_discount_group(req):
    return _retrieve(req, "discount_groups", "discount_group_id")

def _create_discount_group(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    if _unknown_field(body, ["name"]) != None:
        return _error(400, "bad_request", "Unknown discount group field.")
    if not _text(body.get("name")):
        return _error(400, "bad_request", "Supply a discount group name.")
    now = _now()
    doc = {"id": _id("dsg"), "name": body["name"], "status": "active", "created_at": now, "updated_at": now, "import_meta": None}
    store_collection("discount_groups").insert(doc)
    _emit("discount_group.created", doc)
    return _response(201, doc)

def _update_discount_group(req):
    err = _auth(req)
    if err:
        return err
    groups = store_collection("discount_groups")
    doc = groups.get(req["params"]["discount_group_id"])
    if doc == None:
        return _error(404, "not_found", "Unknown discount group.")
    body = _object(req.get("body"))
    if _unknown_field(body, ["name", "status"]) != None:
        return _error(400, "bad_request", "Unknown discount group field.")
    if not _text(body.get("name")) and body.get("status") == None:
        return _error(400, "bad_request", "Supply a discount group field to update.")
    if body.get("name") != None:
        if not _text(body["name"]):
            return _error(400, "bad_request", "Discount group name cannot be empty.")
        doc["name"] = body["name"]
    if body.get("status") != None:
        if body["status"] not in ["active", "archived"]:
            return _error(400, "bad_request", "Discount group status must be active or archived.")
        doc["status"] = body["status"]
    doc["updated_at"] = _now()
    groups.update(doc["id"], doc)
    _emit("discount_group.updated", doc)
    return _response(200, doc)

def _list_discounts(req):
    return _list(req, "discounts")

def _get_discount(req):
    return _retrieve(req, "discounts", "discount_id")

def _valid_discount(body, creating):
    if creating and (not _text(body.get("description")) or body.get("type") not in ["percentage", "flat", "flat_per_seat"] or body.get("amount") == None):
        return "Supply description, a supported type, and amount."
    if body.get("mode") != None and body["mode"] not in ["standard", "custom"]:
        return "Discount mode must be standard or custom."
    if body.get("type") != None and body["type"] not in ["percentage", "flat", "flat_per_seat"]:
        return "Discount type must be percentage, flat, or flat_per_seat."
    if body.get("status") != None and body["status"] not in ["active", "archived"]:
        return "Discount status must be active or archived."
    amount = body.get("amount")
    kind = body.get("type")
    if amount != None:
        if type(amount) != "string":
            return "Discount amount must be a string."
        pieces = amount.split(".")
        if kind == "percentage":
            if len(pieces) > 2 or not pieces[0].isdigit() or (len(pieces) == 2 and (not pieces[1].isdigit() or len(pieces[1]) > 2)):
                return "Percentage discount must be between 0.01 and 100."
            hundredths = int(pieces[0]) * 100 + (int((pieces[1] + "00")[:2]) if len(pieces) == 2 else 0)
            if hundredths < 1 or hundredths > 10000:
                return "Percentage discount must be between 0.01 and 100."
        elif not _valid_amount(amount) or int(amount) < 1:
            return "Flat discount amount must be a positive integer string."
    group_id = body.get("discount_group_id")
    if group_id != None and store_collection("discount_groups").get(group_id) == None:
        return "Unknown discount_group_id."
    if body.get("usage_limit") != None and (type(body["usage_limit"]) != "int" or body["usage_limit"] < 1):
        return "usage_limit must be a positive integer."
    if body.get("maximum_recurring_intervals") != None and (type(body["maximum_recurring_intervals"]) != "int" or body["maximum_recurring_intervals"] < 1):
        return "maximum_recurring_intervals must be a positive integer."
    if body.get("recur") != None and type(body["recur"]) != "bool":
        return "recur must be a boolean."
    if body.get("enabled_for_checkout") != None and type(body["enabled_for_checkout"]) != "bool":
        return "enabled_for_checkout must be a boolean."
    if body.get("type") in ["flat", "flat_per_seat"] and not _text(body.get("currency_code")):
        return "Flat discounts need a currency_code."
    if body.get("code") != None and body["code"] != "":
        code = body["code"]
        if type(code) != "string" or len(code) > 32 or not code.isalnum():
            return "Discount code must use up to 32 letters and numbers."
    return None

def _create_discount(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    unknown = _unknown_field(body, _DISCOUNT_FIELDS)
    if unknown != None:
        return _error(400, "bad_request", "Unknown discount field: " + unknown)
    problem = _valid_discount(body, True)
    if problem:
        return _error(400, "bad_request", problem)
    now = _now()
    doc = _copy_allowed({"id": _id("dsc"), "status": "active", "mode": "standard", "enabled_for_checkout": True, "recur": False, "maximum_recurring_intervals": None, "usage_limit": None, "restrict_to": None, "expires_at": None, "custom_data": None, "discount_group_id": None, "currency_code": None, "times_used": 0, "created_at": now, "updated_at": now, "import_meta": None}, body, _DISCOUNT_FIELDS)
    if not _text(doc.get("code")) and doc.get("enabled_for_checkout"):
        doc["code"] = "STUNT" + _id("code")[-10:].upper()
    if doc.get("code") != None:
        if type(doc["code"]) != "string" or len(doc["code"]) > 32 or not doc["code"].isalnum():
            return _error(400, "bad_request", "Discount code must use up to 32 letters and numbers.")
        for previous in store_collection("discounts").list():
            if previous.get("code") and previous["code"].lower() == doc["code"].lower():
                return _error(400, "bad_request", "Discount code is already in use.")
    if doc.get("type") in ["flat", "flat_per_seat"] and not _text(doc.get("currency_code")):
        return _error(400, "bad_request", "Flat discounts need a currency_code.")
    store_collection("discounts").insert(doc)
    _emit("discount.created", doc)
    return _response(201, doc)

def _update_discount(req):
    err = _auth(req)
    if err:
        return err
    discounts = store_collection("discounts")
    doc = discounts.get(req["params"]["discount_id"])
    if doc == None:
        return _error(404, "not_found", "Unknown discount.")
    body = _object(req.get("body"))
    if not body:
        return _error(400, "bad_request", "Supply at least one discount field to update.")
    unknown = _unknown_field(body, _DISCOUNT_UPDATE_FIELDS)
    if unknown != None:
        return _error(400, "bad_request", "Unknown discount field: " + unknown)
    candidate = dict(doc)
    candidate.update(body)
    problem = _valid_discount(candidate, False)
    if problem:
        return _error(400, "bad_request", problem)
    code = candidate.get("code")
    if code:
        for previous in discounts.list():
            if previous["id"] != doc["id"] and previous.get("code") and previous["code"].lower() == code.lower():
                return _error(400, "bad_request", "Discount code is already in use.")
    _copy_allowed(doc, body, _DISCOUNT_UPDATE_FIELDS)
    doc["updated_at"] = _now()
    discounts.update(doc["id"], doc)
    _emit("discount.updated", doc)
    return _response(200, doc)

def _pricing_preview(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    data, err = _prepare_transaction(body, preview = True)
    if err:
        return err
    return _response(200, data)

# Route entry points.
def on_list_products(req): return _list_products(req)
def on_get_product(req): return _get_product(req)
def on_create_product(req): return _create_product(req)
def on_update_product(req): return _update_product(req)
def on_list_prices(req): return _list_prices(req)
def on_get_price(req): return _get_price(req)
def on_create_price(req): return _create_price(req)
def on_update_price(req): return _update_price(req)
def on_list_discount_groups(req): return _list_discount_groups(req)
def on_get_discount_group(req): return _get_discount_group(req)
def on_create_discount_group(req): return _create_discount_group(req)
def on_update_discount_group(req): return _update_discount_group(req)
def on_list_discounts(req): return _list_discounts(req)
def on_get_discount(req): return _get_discount(req)
def on_create_discount(req): return _create_discount(req)
def on_update_discount(req): return _update_discount(req)
def on_pricing_preview(req): return _pricing_preview(req)
