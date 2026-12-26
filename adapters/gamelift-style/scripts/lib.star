_REGION = "us-west-2"
_ACCOUNT = "0000" + "0000" + "0000"
_FLEET = "fleet-local"
_ALIAS = "alias-local"
_RESOURCE = "arn:aws:gamelift:" + _REGION + ":" + _ACCOUNT + ":"
_QUEUE_PREFIX = _RESOURCE + "gamesessionqueue/"
_SESSION_PREFIX = "arn:aws:gamelift:" + _REGION + "::gamesession/" + _FLEET + "/"
_EVENTS = {
    "FULFILLED": "PlacementFulfilled",
    "TIMED_OUT": "PlacementTimedOut",
    "CANCELLED": "PlacementCancelled",
    "FAILED": "PlacementFailed",
}

def _error(name, message, status = 400):
    # The Go SDK reads Message for modeled errors and message for generic errors.
    body = {"__type": "com.amazonaws.gamelift#" + name, "message": message}
    if name in ("GameSessionFullException", "InvalidRequestException", "NotFoundException"):
        body["Message"] = message
    return status, body

def _invalid(message):
    return _error("InvalidRequestException", message)

def _reply(result, binary):
    code, body = result
    headers = {"Content-Type": "application/x-amz-json-1.1"}
    if binary:
        headers = {"Content-Type": "application/cbor", "Smithy-Protocol": "rpc-v2-cbor"}
        # Collections round-trip through JSON. Restore Smithy integer fields
        # before encoding, because CBOR distinguishes 2 from 2.0 on the wire.
        for item in body.get("GameSessions", []) + body.get("PlayerSessions", []) + [body.get("GameSessionPlacement", {})]:
            for field in ["MaximumPlayerSessionCount", "CurrentPlayerSessionCount", "Port"]:
                if field in item:
                    item[field] = int(item[field])
        body = cbor.encode(body, epoch_fields = ["StartTime", "EndTime", "CreationTime"])
    return respond(code, body, headers)

# Verify the synthetic SDK signature on the two POST routes. Neither uses
# query parameters or URI escapes. Like sqs-style we use AWS's example pair.
def _signed(req):
    auth = req.headers.get("Authorization", "")
    prefix = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/"
    if not auth.startswith(prefix) or req.query:
        return False
    parts = auth[len(prefix):].split(", ")
    if len(parts) != 3 or not parts[1].startswith("SignedHeaders=") or not parts[2].startswith("Signature="):
        return False
    stamp = req.headers.get("X-Amz-Date", "")
    scope = parts[0]
    if len(stamp) != 16 or scope != stamp[:8] + "/" + _REGION + "/gamelift/aws4_request":
        return False
    names = parts[1][len("SignedHeaders="):]
    signed = names.split(";")
    if len(signed) > 40 or "host" not in signed or "x-amz-date" not in signed:
        return False
    fields = []
    for name in signed:
        value = req.host if name == "host" else req.headers.get(name)
        if value == None:
            return False
        fields.append(name + ":" + " ".join(value.split()) + "\n")
    canonical = "POST\n" + req.path + "\n\n" + "".join(fields) + "\n" + names + "\n" + crypto.sha256(req.raw_body)
    message = "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + crypto.sha256(canonical)
    key = "AWS4" + "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
    for component in scope.split("/"):
        key = crypto.base64_decode(crypto.hmac_sha256(key, component, "base64"))
    return crypto.hmac_sha256(key, message, "hex") == parts[2][len("Signature="):]

def _dispatch(req, op, body, binary):
    if not _signed(req) or profile_active() == "access-denied":
        return _reply(_error("AccessDeniedException", "Use the simulator's example credentials and region.", 403), binary)
    if type(body) != "dict":
        return _reply(_invalid("Expected a request object."), binary)
    if op == "StartGameSessionPlacement":
        result = _start(body)
    elif op in ("DescribeGameSessionPlacement", "StopGameSessionPlacement"):
        result = _describe(body, op == "StopGameSessionPlacement")
    elif op in ("DescribeGameSessions", "SearchGameSessions"):
        result = _sessions(body, op == "SearchGameSessions")
    elif op == "CreatePlayerSessions":
        result = _reserve(body)
    else:
        result = _error("UnknownOperationException", "Unsupported GameLift operation.")
    return _reply(result, binary)

def _valid_name(value, limit):
    return type(value) == "string" and 0 < len(value) and len(value) <= limit and value.replace("-", "a").isalnum()

def _placement(pid):
    for row in store_collection("placements").list():
        if row["placement"]["PlacementId"] == pid:
            return row
    return None

def _start(body):
    pid = body.get("PlacementId")
    queue = body.get("GameSessionQueueName")
    size = body.get("MaximumPlayerSessionCount")
    if type(queue) == "string" and queue.startswith(_QUEUE_PREFIX):
        queue = queue[len(_QUEUE_PREFIX):]
    if "PriorityConfigurationOverride" in body:
        return _invalid("The local queue does not support location priorities.")
    if not _valid_name(pid, 48) or not _valid_name(queue, 256):
        return _invalid("Provide a placement ID and queue name.")
    if type(size) not in ("int", "float") or size < 0 or size > 200 or int(size) != size:
        return _invalid("Provide a capacity from 0 to 200.")
    desired = body.get("DesiredPlayerSessions", [])
    if type(desired) != "list" or len(desired) > size:
        return _invalid("Invalid desired player count.")
    seen = {}
    for entry in desired:
        if type(entry) != "dict" or type(entry.get("PlayerId")) != "string" or not entry["PlayerId"] or entry["PlayerId"] in seen:
            return _invalid("Provide distinct desired player IDs.")
        seen[entry["PlayerId"]] = True
    for field in ["GameSessionName", "GameSessionData"]:
        if type(body.get(field, "")) != "string":
            return _invalid("Expected text for " + field + ".")
    props = body.get("GameProperties", [])
    if type(props) != "list" or len(props) > 16:
        return _invalid("Provide at most 16 game properties.")
    for prop in props:
        if type(prop) != "dict" or type(prop.get("Key")) != "string" or type(prop.get("Value")) != "string":
            return _invalid("Expected string property keys and values.")
    row = _placement(pid)
    if row != None:
        return _invalid("Placement ID already used.")
    placement = {
        "PlacementId": pid, "GameSessionQueueName": queue, "Status": "PENDING",
        "StartTime": clock.now_unix(), "MaximumPlayerSessionCount": size,
    }
    for field in ["GameSessionName", "GameSessionData", "GameProperties", "PlayerLatencies"]:
        if field in body:
            placement[field] = body[field]
    store_collection("placements").insert({
        "placement": placement, "desired": desired, "started": clock.now_rfc3339(),
        "sequence": store_kv_incr("sequence", "placement"),
    })
    return 200, {"GameSessionPlacement": placement}

def _describe(body, stop):
    row = _placement(body.get("PlacementId"))
    if row == None:
        return _error("NotFoundException", "Unknown placement.")
    if stop and row["placement"]["Status"] == "FULFILLED":
        return _invalid("The game session has already been created.")
    if stop and row["placement"]["Status"] == "PENDING":
        _finish(row, "CANCELLED")
    return 200, {"GameSessionPlacement": row["placement"]}

def _new_player(session, player, data):
    result = {
        "PlayerSessionId": "psess-" + str(store_kv_incr("sequence", "player")),
        "PlayerId": player, "CreationTime": clock.now_unix(), "Status": "RESERVED",
    }
    for field in ["GameSessionId", "IpAddress", "DnsName", "Port", "FleetId", "FleetArn"]:
        result[field] = session[field]
    if data != None:
        result["PlayerData"] = data
    return result

def _allocate(row, detail):
    p = row["placement"]
    arn = _SESSION_PREFIX + p["PlacementId"]
    session = {
        "GameSessionId": arn, "FleetId": _FLEET,
        "FleetArn": _RESOURCE + "fleet/" + _FLEET,
        "PlayerGatewayStatus": "DISABLED", "ComputeName": "local",
        "Status": "ACTIVE", "PlayerSessionCreationPolicy": "ACCEPT_ALL",
        "CreationTime": p["EndTime"], "CurrentPlayerSessionCount": len(row["desired"]),
        "MaximumPlayerSessionCount": p["MaximumPlayerSessionCount"],
        "Location": _REGION, "IpAddress": "127.0.0.1", "DnsName": "localhost", "Port": 7777,
    }
    if "GameSessionName" in p:
        session["Name"] = p["GameSessionName"]
    for field in ["GameSessionData", "GameProperties"]:
        if field in p:
            session[field] = p[field]
    p.update({"GameSessionArn": arn, "GameSessionId": arn, "GameSessionRegion": _REGION, "PlacedPlayerSessions": []})
    for field in ["IpAddress", "DnsName", "Port", "PlayerGatewayStatus"]:
        p[field] = session[field]
    detail.update({
        "gameSessionArn": arn, "gameSessionRegion": _REGION, "gameSessionLocation": _REGION,
        "ipAddress": session["IpAddress"], "dnsName": session["DnsName"], "port": str(session["Port"]),
        "placedPlayerSessions": [], "playerGatewayStatus": "DISABLED", "computeName": "local",
    })
    for player in row["desired"]:
        reserved = _new_player(session, player["PlayerId"], player.get("PlayerData"))
        p["PlacedPlayerSessions"].append({"PlayerId": reserved["PlayerId"], "PlayerSessionId": reserved["PlayerSessionId"]})
        detail["placedPlayerSessions"].append({"playerId": reserved["PlayerId"], "playerSessionId": reserved["PlayerSessionId"]})
    row["session"] = session

def _finish(row, status):
    p = row["placement"]
    p.update({"Status": status, "EndTime": clock.now_unix()})
    ended = clock.now_rfc3339()
    detail = {"type": _EVENTS[status], "placementId": p["PlacementId"], "startTime": row["started"], "endTime": ended}
    if status == "FULFILLED":
        _allocate(row, detail)
    queue = p["GameSessionQueueName"]
    digest = crypto.sha256("placement/" + p["PlacementId"])
    eid = "-".join([digest[:8], digest[8:12], digest[12:16], digest[16:20], digest[20:32]])
    event = {
        "version": "0", "id": eid, "detail-type": "GameLift Queue Placement Event",
        "source": "aws.gamelift", "account": _ACCOUNT, "time": ended, "region": _REGION,
        "resources": [_QUEUE_PREFIX + queue],
        "detail": detail,
    }
    row["notification"] = {
        "Type": "Notification", "MessageId": eid, "Timestamp": ended,
        "TopicArn": "arn:aws:sns:" + _REGION + ":" + _ACCOUNT + ":" + queue,
        "Message": json.encode(event),
    }
    store_collection("placements").update(row["id"], row)

def _valid_session(value):
    return type(value) == "string" and value.startswith("arn:aws:gamelift:") and ":gamesession/" in value

def _sessions(body, search):
    selectors = [k for k in ["GameSessionId", "AliasId", "FleetId"] if k in body]
    if len(selectors) != 1 or (search and "GameSessionId" in selectors):
        return _invalid("Choose one game session, fleet or alias.")
    if "GameSessionId" in selectors and not _valid_session(body["GameSessionId"]):
        return _invalid("Provide the full game session ARN.")
    if body.get("AliasId", _ALIAS) not in (_ALIAS, _RESOURCE + "alias/" + _ALIAS) or body.get("FleetId", _FLEET) not in (_FLEET, _RESOURCE + "fleet/" + _FLEET):
        return _error("NotFoundException", "Unknown alias or fleet.")
    limit = body.get("Limit", 20)
    if type(limit) not in ("int", "float") or int(limit) != limit or limit < 1 or limit > 100:
        return _invalid("Limit must be between 1 and 100.")
    sort = body.get("SortExpression", "creationTimeMillis ASC")
    if type(sort) != "string" or sort.lower() not in ("creationtimemillis asc", "creationtimemillis desc"):
        return _invalid("Use creationTimeMillis ASC or DESC.")
    expr = body.get("FilterExpression", "")
    if expr not in ("", "hasAvailablePlayerSessions = true", "hasAvailablePlayerSessions = false"):
        return _invalid("Unsupported search filter.")
    rows = []
    for row in store_collection("placements").list():
        s = row.get("session")
        if not s:
            continue
        if body.get("GameSessionId", s["GameSessionId"]) != s["GameSessionId"]:
            continue
        if body.get("StatusFilter", "ACTIVE") != "ACTIVE" or body.get("Location", _REGION) != _REGION:
            continue
        if expr and expr.endswith("true") != (s["CurrentPlayerSessionCount"] < s["MaximumPlayerSessionCount"]):
            continue
        rows.append((s["CreationTime"], row["sequence"], s))
    rows = sorted(rows, reverse = sort.lower().endswith("desc"))
    start = 0
    token = body.get("NextToken")
    if token != None:
        if type(token) != "string" or not token.startswith("page-") or len(token) > 16 or not token[5:].isdigit():
            return _invalid("Invalid pagination token.")
        start = int(token[5:])
        if start >= len(rows):
            return _invalid("Expired pagination token.")
    end = start + int(limit)
    result = {"GameSessions": [entry[2] for entry in rows[start:end]]}
    if end < len(rows):
        result["NextToken"] = "page-" + str(end)
    return 200, result

def _reserve(body):
    if not _valid_session(body.get("GameSessionId")):
        return _invalid("Provide the full game session ARN.")
    ids = body.get("PlayerIds")
    data = body.get("PlayerDataMap", {})
    if type(ids) != "list" or len(ids) < 1 or len(ids) > 25 or type(data) != "dict":
        return _invalid("Provide 1 to 25 player IDs and optional player data.")
    for player in ids:
        if type(player) != "string" or not player or len(player) > 1024 or type(data.get(player, "")) != "string" or len(data.get(player, "")) > 2048:
            return _invalid("Invalid player ID or player data.")
    for row in store_collection("placements").list():
        s = row.get("session")
        if s and body.get("GameSessionId") == s["GameSessionId"]:
            if s["CurrentPlayerSessionCount"] + len(ids) > s["MaximumPlayerSessionCount"]:
                return _error("GameSessionFullException", "Not enough available player sessions.")
            players = [_new_player(s, player, data.get(player)) for player in ids]
            s["CurrentPlayerSessionCount"] += len(ids)
            store_collection("placements").update(row["id"], row)
            return 200, {"PlayerSessions": players}
    return _error("NotFoundException", "Unknown game session.")
