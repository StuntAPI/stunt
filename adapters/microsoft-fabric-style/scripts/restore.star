def on_restore_point(req):
    item, err = _lookup(req)
    if err:
        return err
    warehouse = item["id"]
    points = store_collection("restore_points")
    key = "definition/" + warehouse
    point_id = req.params.get("restorePointId")
    if not point_id:
        if req.method == "GET":
            return _page(req, [p["point"] for p in points.list() if p["warehouse"] == warehouse])
        point, err = _point_fields(req.body, {"displayName": "Local restore point"})
        if err:
            return err
        point_id = str(store_kv_incr("fabric", "restore_sequence"))
        point.update({
            "id": point_id,
            "creationMode": "UserDefined",
            "creationDetails": {"eventDateTime": clock.now_rfc3339()},
        })
        # Keep the saved definition outside the public restore point metadata.
        points.insert({"id": point_id, "warehouse": warehouse, "point": point, "definition": store_kv_get("fabric", key)})
        return _complete(req, 201, point)
    saved = points.get(point_id)
    if not saved or saved["warehouse"] != warehouse:
        return _error(404, "RestorePointNotFound", "Restore point not found in this warehouse.")
    if req.method == "DELETE":
        points.delete(point_id)
        return respond(200)
    if req.method == "POST":
        if saved["definition"] == None:
            store_kv_delete("fabric", key)
        else:
            store_kv_set("fabric", key, saved["definition"])
        return _complete(req, 200)
    if req.method == "PATCH":
        fields, err = _point_fields(req.body, saved["point"])
        if err:
            return err
        saved["point"].update(fields)
        points.update(point_id, saved)
    return respond(200, saved["point"])

def _point_fields(body, fallback):
    fields, err = _metadata(body, fallback, 512)
    if err:
        return None, err
    if len(list(fields["displayName"].codepoints())) > 128:
        return None, _invalid("Restore point names allow at most 128 characters.")
    return fields, None
