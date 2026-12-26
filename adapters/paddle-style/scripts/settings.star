# Local account data. Never use live credentials, hosts or network ranges.
_ACCOUNT = "slr_" + "0" * 25 + "1"
_DOMAIN = "chedom_" + "0" * 25 + "1"
_VERIFICATION = "slrvrf_" + "0" * 25 + "1"
_METHODS = "alipay apple_pay bancontact blik card google_pay ideal kakao_pay mb_way naver_pay payco paypal pix samsung_pay south_korea_local_card upi wechat_pay".split()
_CURRENCIES = "ARS AUD BRL CAD CHF CLP CNY COP CZK DKK EUR GBP HKD HUF ILS INR JPY KRW MXN NOK NZD PEN PLN RUB SEK SGD THB TRY TWD UAH USD VND ZAR".split()
_BALANCES = ["AUD", "CAD", "EUR", "GBP", "USD"]

def _account():
    return {
        "id": _ACCOUNT, "legacy_id": "1", "display_name": "Demo Studio",
        "legal_name": "Demo Studio Ltd", "website": "https://shop.test",
        "email": store_kv_get("paddle_settings", "contact") or "owner@example.test",
    }

def on_get_api_root(req):
    caller = {"auth_type": None, "account": None, "permissions": []}
    if req["headers"].get("Authorization"):
        err = _auth(req)
        if err:
            return err
        caller = {"auth_type": "api_key", "account": {"id": _ACCOUNT, "name": _account()["display_name"]}, "permissions": ["customer.read", "transaction.read", "transaction.write", "subscription.read"]}
    return _response(200, {
        "api": {"name": "Paddle API", "version": "1", "environment": "sandbox", "documentation_url": "https://developer.paddle.com/api-reference/overview"},
        "caller": caller,
    })

def on_get_account(req):
    return _auth(req) or _response(200, _account())

def on_patch_account(req):
    err = _auth(req)
    if err:
        return err
    data = _object(req.get("body"))
    email = data.get("email")
    if len(data) != 1 or not _text(email) or len(email) > 190 or len(email.split("@")) != 2 or not all(email.split("@")) or "." not in email.split("@")[1] or len(email.split()) != 1:
        return _error(400, "bad_request", "Expected one contact email address.")
    store_kv_set("paddle_settings", "contact", email)
    return _response(200, _account())

def on_list_client_tokens(req):
    return _list(req, "client_tokens")

def on_get_client_token(req):
    return _retrieve(req, "client_tokens", "client_token_id")

def on_create_client_token(req):
    err = _auth(req)
    if err:
        return err
    data = _object(req.get("body"))
    name = data.get("name")
    description = data.get("description")
    if not _text(name) or len(name) > 150 or any([k not in ["name", "description"] for k in data]):
        return _error(400, "bad_request", "Supply a client token name of up to 150 characters.")
    if description != None and (not _text(description) or len(description) > 500):
        return _error(400, "bad_request", "Invalid client token description.")
    now = clock.now_rfc3339()
    token = {"id": _id("ctkn"), "name": name, "description": description,
             "token": _id("test"), "status": "active", "created_at": now, "updated_at": now, "revoked_at": None}
    store_collection("client_tokens").insert(token)
    _emit("client_token.created", token)
    return _response(201, token)

def on_update_client_token(req):
    err = _auth(req)
    if err:
        return err
    tokens = store_collection("client_tokens")
    token = tokens.get(req["params"]["client_token_id"])
    if not token:
        return _error(404, "not_found", "Unknown client token.")
    data = _object(req.get("body"))
    status = data.get("status")
    if len(data) != 1 or status not in ["revoked", "active"]:
        return _error(400, "bad_request", "Expected a token status.")
    if token["status"] == "revoked" and status == "active":
        return _error(400, "bad_request", "Revoked tokens cannot be reactivated.")
    if token["status"] != status:
        token["status"] = status
        token["revoked_at"] = clock.now_rfc3339()
        token["updated_at"] = token["revoked_at"]
        tokens.update(token["id"], token)
        _emit("client_token.revoked", token)
    return _response(200, token)

def _domain():
    if store_kv_get("paddle_settings", "deleted_domain"):
        return None
    now = "2024-01-01T00:00:00Z"
    verified = store_kv_get("paddle_settings", "apple_pay")
    return {"id": _DOMAIN, "domain": "shop.test", "status": "approved",
            "created_at": now, "updated_at": verified or now,
            "payment_method_verification": {"apple_pay": {"status": "verified" if verified else "unverified"}}}

def on_list_checkout_domains(req):
    doc = _domain()
    return _auth(req) or _list_data(req, [doc] if doc else [])

def _domain_action(req, action):
    err = _auth(req)
    if err:
        return err
    if req["params"]["domain_id"] != _DOMAIN or not _domain():
        return _error(404, "not_found", "Unknown checkout domain.")
    if action == "delete":
        store_kv_set("paddle_settings", "deleted_domain", "yes")
        return respond(204, None)
    if action == "verify":
        if req.get("body") != {"payment_method": "apple_pay"}:
            return _error(400, "bad_request", "Expected apple_pay.")
        store_kv_set("paddle_settings", "apple_pay", clock.now_rfc3339())
    return _response(200, _domain())

def on_get_checkout_domain(req):
    return _domain_action(req, "read")

def on_delete_checkout_domain(req):
    return _domain_action(req, "delete")

def on_verify_checkout_domain_payment_method(req):
    return _domain_action(req, "verify")

def _verification():
    now = "2024-01-01T00:00:00Z"
    return {"id": _VERIFICATION, "verification_type": "onboarding", "status": "completed", "created_at": now, "updated_at": now,
            "steps": [{"id": "slrvrfstp_" + "0" * 25 + "1", "key": "account_setup", "status": "completed", "created_at": now, "updated_at": now, "expires_at": None}]}

def on_list_verifications(req):
    return _auth(req) or _list_data(req, [_verification()])

def on_get_verification(req):
    err = _auth(req)
    if err:
        return err
    if req["params"]["verification_id"] != _VERIFICATION:
        return _error(404, "not_found", "Unknown verification.")
    return _response(200, _verification())

def on_get_ip_addresses(req):
    return _response(200, {"ipv4_cidrs": ["192.0.2.1/32"]})

def _countries():
    return [
        {"iso": iso, "iso3": iso3, "name": name.upper(), "printable_name": name,
         "allow_sales": True, "uses_postal_code": True, "has_regions": iso in ["US", "CA", "AU"],
         "transaction_currency": currency, "payout_currency": currency, "tax_mode": "external" if iso == "US" else "internal"}
        for iso, iso3, name, currency in [
            ("US", "USA", "United States", "USD"), ("GB", "GBR", "United Kingdom", "GBP"),
            ("DE", "DEU", "Germany", "EUR"), ("AU", "AUS", "Australia", "AUD"), ("CA", "CAN", "Canada", "CAD"),
        ]
    ]

def on_list_countries(req):
    return _response(200, _countries())

def on_list_currencies(req):
    return _response(200, [{"code": c, "name": c, "can_be_balance": c in _BALANCES,
                            "applicable_countries": [row["iso"] for row in _countries() if row["transaction_currency"] == c],
                            "decimal_places": 0 if c in ["CLP", "JPY", "KRW", "VND"] else 2, "minimum_payment_amount": "100"}
                           for c in _CURRENCIES])

def _defaults(key):
    if key == "currency-conversions":
        return {code: {"enabled": code in _BALANCES} for code in _CURRENCIES}
    if key == "checkout-payment-methods":
        return {"payment_methods": {m: {"available": True, "enabled": m in ["card", "paypal"]} for m in _METHODS}}
    return {
        "balance-currency": {"enabled": _BALANCES, "primary": "USD", "preferred": "USD"},
        "checkout-features": {"audience_opt_in": "choice", "discounts_enabled": True, "saved_payment_methods_enabled": True},
        "checkout-recovery": {"enabled": False, "discount": None},
        "checkout-styles-overlay": {"primary_checkout_color": None},
        "checkout-url": {"default_url": None},
        "statement-descriptor": {"name": "DEMO", "preview": {"default": "PADDLE.NET* DEMO", "paypal": "PAYPAL *PADDLE.NET"}},
        "tax": {"default_tax_mode": "location"},
    }[key]

def _change_setting(key, doc, patch):
    if not patch or any([k not in doc for k in patch]):
        return False
    if key in ["checkout-payment-methods", "currency-conversions"]:
        fields = _object(patch.get("payment_methods")) if key == "checkout-payment-methods" else patch
        methods = doc["payment_methods"] if key == "checkout-payment-methods" else doc
        if not fields:
            return False
        for k, v in fields.items():
            if k not in methods or len(_object(v)) != 1 or type(v.get("enabled")) != "bool":
                return False
            methods[k]["enabled"] = v["enabled"]
        return True
    if key == "balance-currency":
        if len(patch) != 1 or patch.get("preferred") not in _BALANCES:
            return False
        doc["primary"] = patch["preferred"]
    if key == "checkout-features":
        for k, v in patch.items():
            if k == "audience_opt_in":
                if v not in ["never", "choice"]:
                    return False
            elif type(v) != "bool":
                return False
    if key == "checkout-recovery":
        if "enabled" in patch and type(patch["enabled"]) != "bool":
            return False
        if patch.get("discount") != None:
            d = _object(patch["discount"])
            amount = d.get("amount")
            if len(d) != 2 or d.get("type") != "percentage" or not _text(amount) or not amount.isdigit() or len(amount) > 3 or amount.startswith("0") or int(amount) > 100:
                return False
    if key == "checkout-styles-overlay":
        color = patch["primary_checkout_color"]
        if color != None and (not _text(color) or len(color) != 7 or not color.startswith("#") or not all([c in "0123456789abcdef" for c in color[1:].lower().elems()])):
            return False
    if key == "checkout-url":
        url = patch["default_url"]
        if url != None and (not _text(url) or len(url) > 1000 or not url.startswith("https://") or not url[8:].split("/")[0] or len(url.split()) != 1):
            return False
    if key == "statement-descriptor":
        name = patch.get("name")
        if len(patch) != 1 or not _text(name) or len(name) < 2 or len(name) > 10 or name.startswith(".") or name.endswith(".") or not all([c in "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789. " for c in name.elems()]):
            return False
        doc["preview"]["default"] = "PADDLE.NET* " + name
    if key == "tax" and patch["default_tax_mode"] not in ["inclusive", "exclusive", "location"]:
        return False
    doc.update(patch)
    return True

def _account_setting(req):
    err = _auth(req)
    if err:
        return err
    key = req["path"].split("/")[-1]
    raw = store_kv_get("paddle_settings", key)
    data = json.decode(raw) if raw else _defaults(key)
    if req["method"] == "PATCH":
        if not _change_setting(key, data, _object(req.get("body"))):
            return _error(400, "bad_request", "Invalid settings update.")
        store_kv_set("paddle_settings", key, json.encode(data))
    return _response(200, data)

def on_get_balance_currency(req):
    return _account_setting(req)

def on_update_balance_currency(req):
    return _account_setting(req)

def on_get_checkout_features(req):
    return _account_setting(req)

def on_update_checkout_features(req):
    return _account_setting(req)

def on_get_checkout_payment_method_settings(req):
    return _account_setting(req)

def on_update_checkout_payment_method_settings(req):
    return _account_setting(req)

def on_get_checkout_recovery(req):
    return _account_setting(req)

def on_update_checkout_recovery(req):
    return _account_setting(req)

def on_get_checkout_styles_overlay(req):
    return _account_setting(req)

def on_update_checkout_styles_overlay(req):
    return _account_setting(req)

def on_get_checkout_url(req):
    return _account_setting(req)

def on_update_checkout_url(req):
    return _account_setting(req)

def on_get_currency_conversions(req):
    return _account_setting(req)

def on_update_currency_conversions(req):
    return _account_setting(req)

def on_get_statement_descriptor_settings(req):
    return _account_setting(req)

def on_update_statement_descriptor_settings(req):
    return _account_setting(req)

def on_get_tax_settings(req):
    return _account_setting(req)

def on_update_tax_settings(req):
    return _account_setting(req)
