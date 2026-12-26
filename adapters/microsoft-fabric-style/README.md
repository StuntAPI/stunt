# Microsoft Fabric-style Warehouse REST simulator (unofficial)

Use this adapter to exercise a client against synthetic Warehouse v1 resources on
a local Stunt server. See the [disclaimer](DISCLAIMER).

## Start a local workspace

Save this as `stunt.yaml` at the repository root and run `stunt up`.

```yaml
version: 1
network:
  mode: port
  base_port: 8000
services:
  fabric:
    adapter: ./adapters/microsoft-fabric-style
```

Use a synthetic bearer value. The adapter checks the authorization scheme and
token presence only. It does not validate signatures, scopes, tenants or roles.
Never send real credentials.

```sh
base=http://127.0.0.1:8000/v1
auth='Authorization: Bearer synthetic-local'
curl -sS -H "$auth" "$base/workspaces"
warehouses="$base/workspaces/00000000-0000-4000-8000-000000000001/warehouses"
curl -sS -H "$auth" -H 'Content-Type: application/json' \
  -d '{"displayName":"Sales"}' "$warehouses"
curl -sS -H "$auth" "$warehouses"
```

The workspace starts empty. Use the returned warehouse ID to read its
`connectionString`, create a restore point or set the `creationPayload.parentWarehouseId`
of a snapshot. All SQL hosts end in `.invalid`. The adapter operates on REST
metadata only and provides no SQL, TDS, OneLake or compute service.

## Coverage

The [pinned Microsoft specifications](https://github.com/microsoft/fabric-rest-api-specs/tree/13c6764e0b2e213b8a3df5ce58b04bbff841aa56)
supply the [route inventory](../../conformance/surfaces/microsoft-fabric-style.json).
The [HTTP tests](../microsoft_fabric_style_test.go) exercise 30 of those 222
method and path pairs. Run `go test ./adapters -run '^TestFabric'` at the repository root.

| Specification and operations | Routes | HTTP test |
| --- | ---: | --- |
| Core workspace list and get | 2 | TestFabricWarehouse |
| Core operation state and result | 2 | TestFabricOperations |
| Warehouse list, create, get, update, delete and connection string | 6 | TestFabricWarehouse |
| Warehouse get and update definition | 2 | TestFabricRestore |
| Warehouse restore point list, create, get, update, delete and restore | 6 | TestFabricRestore |
| Warehouse connection mode read and set, SQL pools read and update, SQL audit read, update and set actions | 7 | TestFabricSettings |
| WarehouseSnapshot list, create, get, update and delete | 5 | TestFabricSnapshot |

This covers all 21 Warehouse and five WarehouseSnapshot routes, plus four of
196 Core routes. The remaining Core routes and other Fabric services are outside
this simulator's scope. Route coverage does not imply full service behavior.

## Simulation details

- Lists return at most two entries per page. Follow `continuationUri` or send
  `continuationToken` with the original filters. Folder IDs represent one flat
  level. Continuation and polling links use the local port-mode HTTP host.
- By default operations finish synchronously. Start with `stunt up --profile async`
  to exercise HTTP 202 for warehouse and snapshot creation, definition reads
  and updates, restore point creation and restore. Changes take effect immediately.
  The first GET of the `Location` reports `Running`. The next reports `Succeeded`
  and points to the stable result. Polling controls progress. There are no
  background jobs, timeouts, simulated failures or automatic throttling.
- Definitions round-trip as inline Base64 parts in the submitted format.
  Empty warehouses return synthetic examples. The simulator does not compile
  projects, convert formats, process `.platform` metadata or execute SQL.
  Restoring a point replaces the saved definition only.
- Snapshots store a parent ID and UTC timestamp. Delete snapshots before
  deleting their parent. Deletes are immediate even when `hardDelete` is absent.
  There is no recovery window or historical data validation.
- Pool, label and audit settings persist as metadata. The simulator does
  not enforce policies, allocate resources or produce audit events.
