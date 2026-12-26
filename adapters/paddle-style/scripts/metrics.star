# Metrics and reports use the simulator's persisted entities. Values are kept in
# minor units, matching Paddle's currency-valued response fields.

_METRIC_ENTITIES = ["transactions.completed", "adjustments.refunds", "adjustments.chargebacks", "checkouts"]
_REPORT_TYPES = ["adjustments", "adjustment_line_items", "transactions", "transaction_line_items", "products_prices", "discounts", "balance", "payout_reconciliation", "checkouts", "subscriptions"]


def _m_query(req):
    return req.get("query") or {}


def _m_day(value):
    if type(value) != "string" or len(value) != 10 or value[4] != "-" or value[7] != "-":
        return False
    if not value[:4].isdigit() or not value[5:7].isdigit() or not value[8:10].isdigit():
        return False
    year = int(value[:4])
    month = int(value[5:7])
    day = int(value[8:10])
    if year < 1 or month < 1 or month > 12:
        return False
    days = [31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31]
    if year % 4 == 0 and (year % 100 != 0 or year % 400 == 0):
        days[1] = 29
    return day > 0 and day <= days[month - 1]


def _m_window(req):
    q = _m_query(req)
    start = q.get("from")
    end = q.get("to")
    if not _m_day(start) or not _m_day(end):
        return None, None, _error(400, "bad_request", "Provide valid from and to dates in YYYY-MM-DD format.")
    if start > end:
        return None, None, _error(400, "bad_request", "The from date must be before or equal to the to date.")
    return start, end, None


def _m_records(collection):
    return store_collection(collection).list()


def _m_date(doc, field):
    value = doc.get(field) or ""
    return value[:10] if type(value) == "string" and len(value) >= 10 else ""


def _m_amount(value):
    if type(value) == "int" or type(value) == "float":
        return int(value)
    if type(value) == "string" and value.isdigit():
        return int(value)
    return 0


def _m_daily(records, field, start, end, predicate, amount_field = None):
    result = {}
    for doc in records:
        day = _m_date(doc, field)
        if day < start or day > end or not predicate(doc):
            continue
        point = result.get(day, {"amount": 0, "count": 0})
        point["count"] += 1
        if amount_field != None:
            point["amount"] += _m_amount(amount_field(doc))
        result[day] = point
    return result


def _m_daily_result(start, end, daily, kind):
    points = []
    for day in sorted(daily.keys()):
        row = daily[day]
        if kind == "count":
            points.append({"timestamp": day, "count": row["count"]})
        elif kind == "conversion":
            points.append({"timestamp": day, "count": row["count"], "completed_count": row["completed_count"], "rate": row["rate"]})
        elif kind == "amount":
            points.append({"timestamp": day, "amount": str(row["amount"])})
        else:
            points.append({"timestamp": day, "amount": str(row["amount"]), "count": row["count"]})
    data = {"starts_at": start + "T00:00:00Z", "ends_at": end + "T00:00:00Z", "interval": "day", "updated_at": clock.now_rfc3339(), "timeseries": points}
    if kind in ["amount", "revenue"]:
        data["currency_code"] = "USD"
    return data


def _m_metric(req, metric):
    err = _auth(req)
    if err:
        return err
    start, end, err = _m_window(req)
    if err:
        return err
    txns = _m_records("transactions")
    adjustments = _m_records("adjustments")
    if metric == "revenue":
        daily = _m_daily(txns, "updated_at", start, end, lambda d: d.get("status") == "completed", lambda d: _m_amount((_object(d.get("details")).get("totals") or {}).get("grand_total")))
        return _response(200, _m_daily_result(start, end, daily, "revenue"))
    if metric == "refunds" or metric == "chargebacks":
        action = "refund" if metric == "refunds" else "chargeback"
        daily = _m_daily(adjustments, "updated_at", start, end, lambda d: d.get("action") == action and d.get("status") == "approved", lambda d: _m_amount((_object(d.get("totals"))).get("total")))
        return _response(200, _m_daily_result(start, end, daily, "amount"))
    if metric == "checkout-conversion":
        grouped = {}
        for txn in txns:
            day = _m_date(txn, "created_at")
            if day < start or day > end:
                continue
            item = grouped.get(day, {"count": 0, "completed_count": 0})
            item["count"] += 1
            if txn.get("status") == "completed":
                item["completed_count"] += 1
            grouped[day] = item
        for day in grouped:
            count = grouped[day]["count"]
            completed_count = grouped[day]["completed_count"]
            if count == 0 or completed_count == 0:
                grouped[day]["rate"] = "0"
            elif completed_count == count:
                grouped[day]["rate"] = "1"
            else:
                grouped[day]["rate"] = str(completed_count / count)
        return _response(200, _m_daily_result(start, end, grouped, "conversion"))
    if metric == "active-subscribers":
        grouped = {}
        for sub in _m_records("subscriptions"):
            day = _m_date(sub, "updated_at") or _m_date(sub, "created_at")
            if day < start or day > end or sub.get("status") != "active":
                continue
            row = grouped.get(day, {"count": 0})
            row["count"] += 1
            grouped[day] = row
        return _response(200, _m_daily_result(start, end, grouped, "count"))
    if metric in ["monthly-recurring-revenue", "monthly-recurring-revenue-change"]:
        grouped = {}
        for sub in _m_records("subscriptions"):
            day = _m_date(sub, "updated_at") or _m_date(sub, "created_at")
            if day < start or day > end or sub.get("status") != "active":
                continue
            month = day[:7] + "-01"
            grouped[month] = grouped.get(month, 0) + _m_subscription_mrr(sub)
        points = []
        previous = 0
        for day in sorted(grouped.keys()):
            amount = grouped[day]
            if metric == "monthly-recurring-revenue":
                points.append({"timestamp": day, "amount": str(amount)})
            else:
                points.append({"timestamp": day, "amount": str(amount - previous)})
            previous = amount
        return _response(200, {"currency_code": "USD", "starts_at": start + "T00:00:00Z", "ends_at": end + "T00:00:00Z", "interval": "day", "updated_at": clock.now_rfc3339(), "timeseries": points})
    return _error(400, "bad_request", "Unknown metric.")


def _m_subscription_mrr(sub):
    total = 0
    for item in sub.get("items") or []:
        price = _object(_object(item).get("price"))
        cycle = _object(price.get("billing_cycle"))
        freq = cycle.get("frequency") or 1
        interval = cycle.get("interval") or "month"
        factor = 1
        if interval == "year":
            factor = 1
        elif interval == "month":
            factor = 1
        elif interval == "week":
            factor = 4
        elif interval == "day":
            factor = 30
        amount = _m_amount(_object(price.get("unit_price")).get("amount"))
        qty = item.get("quantity") or 1
        if type(qty) in ["int", "float"] and type(freq) in ["int", "float"] and freq > 0:
            total += int(amount * qty * factor / freq)
    return total


def on_active_subscribers(req):
    return _m_metric(req, "active-subscribers")

def on_chargebacks(req):
    return _m_metric(req, "chargebacks")

def on_checkout_conversion(req):
    return _m_metric(req, "checkout-conversion")

def on_monthly_recurring_revenue(req):
    return _m_metric(req, "monthly-recurring-revenue")

def on_monthly_recurring_revenue_change(req):
    return _m_metric(req, "monthly-recurring-revenue-change")

def on_refunds(req):
    return _m_metric(req, "refunds")

def on_revenue(req):
    return _m_metric(req, "revenue")


def _m_explore_def(entity):
    if entity == "transactions.completed":
        return ["product", "country", "billing_cycle"], ["gross_revenue", "id"], "transactions"
    if entity == "adjustments.refunds":
        return ["product", "country", "billing_cycle"], ["amount", "id", "txn_id"], "adjustments"
    if entity == "adjustments.chargebacks":
        return ["product", "country", "billing_cycle"], ["id"], "adjustments"
    if entity == "checkouts":
        return ["product", "country", "billing_cycle"], ["id", "completed_checkouts", "checkout_conversion"], "transactions"
    return None


def on_explore_entities(req):
    err = _auth(req)
    if err:
        return err
    entity = _m_query(req).get("entity")
    if entity != None and entity not in _METRIC_ENTITIES:
        return _error(400, "unknown_entity", "This metric entity is not available in the sandbox.")
    entities = []
    for name in _METRIC_ENTITIES:
        if entity != None and entity != name:
            continue
        dims, measure_names, _ = _m_explore_def(name)
        multi_product = name in ["transactions.completed", "adjustments.chargebacks", "checkouts"]
        dimension_rows = []
        for dim in dims:
            dimension = {"name": dim, "type": "string", "filter_ops": ["in"]}
            if dim == "product" and multi_product or dim == "billing_cycle" and name in ["transactions.completed", "adjustments.chargebacks", "checkouts"]:
                dimension["multi_valued"] = True
            dimension_rows.append(dimension)
        measure_rows = []
        for measure in measure_names:
            if measure == "gross_revenue" or measure == "amount":
                measure_rows.append({"name": measure, "type": "currency", "aggs": ["sum"]})
            elif measure in ["completed_checkouts", "checkout_conversion"]:
                measure_rows.append({"name": measure, "type": "integer" if measure == "completed_checkouts" else "decimal", "aggs": None})
            elif measure == "id" or measure == "txn_id":
                measure_rows.append({"name": measure, "type": "string", "aggs": ["count", "count_distinct"]})
        entities.append({"entity": name, "dimensions": dimension_rows, "measures": measure_rows, "time_dimension": {"intervals": ["day", "week", "month"], "max_lookback_days": 1096}})
    return _response(200, entities)


def on_explore(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    entity = body.get("entity")
    definition = _m_explore_def(entity)
    if definition == None:
        return _error(400, "unknown_entity", "This metric entity is not available in the sandbox.")
    dimensions, allowed_measures, collection = definition
    start = body.get("from")
    end = body.get("to")
    if not _m_day(start) or not _m_day(end) or start > end:
        return _error(400, "bad_request", "Provide a valid from/to date range.")
    requested_dims = body.get("dimensions") or []
    if type(requested_dims) != "list" or len(requested_dims) > 5 or len(requested_dims) != len({str(dim): True for dim in requested_dims}):
        return _error(400, "bad_request", "dimensions must be a unique array of supported fields.")
    for dim in requested_dims:
        if dim not in dimensions:
            return _error(400, "unknown_field", "Unknown dimension field: " + str(dim))
    measures = body.get("measures")
    if type(measures) != "list" or len(measures) == 0:
        return _error(400, "bad_request", "Supply at least one measure.")
    for filter in body.get("filters") or []:
        filter = _object(filter)
        if filter.get("field") not in dimensions:
            return _error(400, "unknown_field", "Unknown filter field.")
        if filter.get("op") != "in" or type(filter.get("value")) != "list":
            return _error(400, "invalid_operator", "Only the in filter operator with an array value is supported.")
    fields = []
    for measure in measures:
        measure = _object(measure)
        field = measure.get("field")
        if field not in allowed_measures:
            return _error(400, "unknown_field", "Unknown measure field: " + str(field))
        derived = field in ["completed_checkouts", "checkout_conversion"]
        agg = measure.get("agg")
        if derived and agg != None:
            return _error(400, "invalid_aggregation", "Derived measures must omit agg.")
        if not derived:
            allowed_aggs = ["sum"] if field in ["gross_revenue", "amount"] else ["count", "count_distinct"]
            if agg == None:
                agg = allowed_aggs[0]
            if agg not in allowed_aggs:
                return _error(400, "invalid_aggregation", "This aggregation is not supported for the measure.")
        fields.append({"name": field if derived else agg + "_" + field, "field": field, "agg": agg, "type": "currency" if field in ["gross_revenue", "amount"] else "decimal" if field == "checkout_conversion" else "integer"})
    order_by = body.get("order_by", [])
    if type(order_by) != "list" or (requested_dims and not order_by):
        return _error(400, "invalid_field", "Provide order_by when grouping by dimensions.")
    sortable = requested_dims + [f["field"] for f in fields] + [f["name"] for f in fields]
    seen = []
    for order in order_by:
        if type(order) != "dict" or order.get("field") not in sortable or order["field"] in seen or order.get("dir") not in ["asc", "desc"]:
            return _error(400, "invalid_field", "Order each selected field at most once using asc or desc.")
        seen.append(order["field"])
    rows = []
    for doc in _m_records(collection):
        stamp_field = "created_at" if collection == "transactions" else "updated_at"
        day = _m_date(doc, stamp_field)
        if day < start or day >= end:
            continue
        if entity == "transactions.completed" and doc.get("status") != "completed":
            continue
        if entity == "adjustments.refunds" and not (doc.get("action") == "refund" and doc.get("status") == "approved"):
            continue
        if entity == "adjustments.chargebacks" and not (doc.get("action") == "chargeback" and doc.get("status") == "approved"):
            continue
        keep = True
        for filter in body.get("filters") or []:
            filter = _object(filter)
            value = doc.get(filter.get("field"))
            if filter.get("field") == "product":
                items = doc.get("items") or []
                value = _object(_object(items[0]).get("price")).get("description") if len(items) else ""
            if str(value or "") not in filter.get("value", []):
                keep = False
        if keep:
            rows.append(doc)
    group_map = {}
    for doc in rows:
        dim_values = {}
        for dim in requested_dims:
            value = doc.get(dim)
            if dim == "product":
                items = doc.get("items") or []
                value = _object(_object(items[0]).get("price")).get("description") if len(items) else ""
            if value == None:
                value = ""
            dim_values[dim] = str(value)
        key = json.encode(dim_values)
        group_map[key] = group_map.get(key, {"dimensions": dim_values, "count": 0, "completed": 0, "amount": 0})
        group_map[key]["count"] += 1
        if doc.get("status") in ["completed", "paid"]:
            group_map[key]["completed"] += 1
        if collection == "transactions":
            group_map[key]["amount"] += _m_amount(_object(_object(doc.get("details")).get("totals")).get("grand_total"))
        else:
            group_map[key]["amount"] += _m_amount(_object(doc.get("totals")).get("total"))
    series = []
    for key in sorted(group_map.keys()):
        group = group_map[key]
        values = {}
        for field in fields:
            if field["field"] in ["id", "txn_id", "completed_checkouts"]:
                amount = group["count"]
            elif field["field"] == "checkout_conversion":
                amount = "1" if group["count"] else "0"
            else:
                amount = str(group["amount"])
            values[field["name"]] = str(amount)
        series.append({"dimensions": group["dimensions"], "timeseries": [{"timestamp": start, "measures": values}]})
    interval = body.get("interval", "month")
    if interval not in ["day", "week", "month"]:
        return _error(400, "bad_request", "interval must be day, week, or month.")
    per_page = body.get("per_page") or 5
    if type(per_page) != "int" or per_page < 1:
        return _error(400, "bad_request", "per_page must be a positive integer.")
    per_page = min(per_page, 50)
    for order in reversed(order_by):
        field = order["field"]
        if field in dimensions:
            series = sorted(series, key = lambda row: str(row["dimensions"].get(field, "")), reverse = order["dir"] == "desc")
        else:
            measure_name = field
            for measure_field in fields:
                if measure_field["field"] == field:
                    measure_name = measure_field["name"]
            series = sorted(series, key = lambda row: int(row["timeseries"][0]["measures"][measure_name]), reverse = order["dir"] == "desc")
    query_text = json.encode(body)
    offset = 0
    after = _m_query(req).get("after")
    if after:
        raw_cursor = store_kv_get("paddle_metrics", after)
        if not raw_cursor:
            return _error(400, "invalid_cursor", "Unknown or expired Explore cursor.")
        cursor = json.decode(raw_cursor)
        if cursor.get("query") != query_text or cursor.get("expires", 0) <= clock.now_unix():
            return _error(400, "invalid_cursor", "Explore cursor does not match this query or has expired.")
        offset = cursor["offset"]
    total = len(series)
    has_more = offset + per_page < total
    page = series[offset:offset + per_page]
    next_cursor = _id("metcur")
    store_kv_set("paddle_metrics", next_cursor, json.encode({"query": query_text, "offset": offset + per_page, "expires": clock.now_unix() + 3600}))
    host = (req.get("headers") or {}).get("Host") or "127.0.0.1"
    next_url = "http://" + host + req["path"] + "?after=" + next_cursor
    meta = {"pagination": {"per_page": per_page, "next": next_url, "has_more": has_more, "estimated_total": total}}
    return _reply(200, {"data": {"entity": entity, "interval": interval, "starts_at": start, "ends_at": end, "updated_at": clock.now_rfc3339(), "fields": {"dimensions": [{"name": dim, "type": "string"} for dim in requested_dims], "measures": fields}, "series": page}, "meta": meta})


def _m_report_rows(report_type):
    if report_type in ["transactions", "transaction_line_items"]:
        return _m_records("transactions")
    if report_type in ["adjustments", "adjustment_line_items"]:
        return _m_records("adjustments")
    if report_type == "subscriptions":
        return _m_records("subscriptions")
    if report_type == "products_prices":
        return _m_records("products") + _m_records("prices")
    if report_type == "discounts":
        return _m_records("discounts")
    return []



def _m_filtered_report_rows(rows, filters):
    selected = []
    for row in rows:
        keep = True
        for filter in filters:
            name = filter["name"]
            operator = filter.get("operator") or "eq"
            expected = filter["value"]
            actual = row.get(name)
            if operator == "eq" and ((type(expected) == "list" and actual not in expected) or (type(expected) != "list" and actual != expected)):
                keep = False
            elif operator == "neq" and actual == expected:
                keep = False
            elif operator == "in" and (type(expected) != "list" or actual not in expected):
                keep = False
            elif operator in ["lt", "lte", "gt", "gte"]:
                left = str(actual or "")
                right = str(expected)
                if (operator == "lt" and not left < right) or (operator == "lte" and not left <= right) or (operator == "gt" and not left > right) or (operator == "gte" and not left >= right):
                    keep = False
        if keep:
            selected.append(row)
    return selected


def on_reports(req):
    err = _auth(req)
    if err:
        return err
    return _list(req, "reports")


def on_create_report(req):
    err = _auth(req)
    if err:
        return err
    body = _object(req.get("body"))
    report_type = body.get("type")
    if report_type not in _REPORT_TYPES:
        return _error(400, "bad_request", "Unsupported report type.")
    filters = body.get("filters") or []
    if type(filters) != "list" or len(filters) > 10:
        return _error(400, "bad_request", "filters must be an array with at most 10 entries.")
    for filter in filters:
        operator = filter.get("operator") if type(filter) == "dict" else None
        if type(filter) != "dict" or not _text(filter.get("name")) or (operator != None and operator not in ["eq", "neq", "lt", "lte", "gt", "gte", "in"]) or "value" not in filter:
            return _error(400, "bad_request", "Each filter requires a name, supported operator, and value.")
    now = clock.now_rfc3339()
    rows = _m_report_rows(report_type)
    rows = _m_filtered_report_rows(rows, filters)
    report = {"id": _id("rep"), "type": report_type, "status": "ready", "rows": len(rows), "filters": filters, "created_at": now, "updated_at": now, "expires_at": None, "_rows": rows}
    store_collection("reports").insert(report)
    return _response(201, report)


def on_get_report(req):
    err = _auth(req)
    if err:
        return err
    report_id = req["params"]["report_id"]
    report = store_collection("reports").get(report_id)
    if report == None:
        return _error(404, "not_found", "Unknown report.")
    return _response(200, {k: v for k, v in report.items() if not k.startswith("_")})


def on_report_download_url(req):
    err = _auth(req)
    if err:
        return err
    report_id = req["params"]["report_id"]
    report = store_collection("reports").get(report_id)
    if report == None:
        return _error(404, "not_found", "Unknown report.")
    if report.get("status") != "ready":
        return _error(400, "report_not_ready", "This report is not ready to download.")
    return _response(200, {"url": "http://127.0.0.1/paddle/reports/" + report_id + ".csv", "expires_at": None})
