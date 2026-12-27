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

With the manifest above, REST checks only the bearer scheme and token presence.
Never send real credentials.

To test app identity, add the following under the fabric service and run
the local `entra-id-style` adapter alongside it.

```yaml
config:
  entra_tenant_id: local-directory
  entra_client_id: reports
```

Request an app token at the local Entra service's
`/local-directory/oauth2/v2.0/token` endpoint with client credentials for
`reports` and scope `https://api.fabric.microsoft.com/.default`. Replace the
placeholder bearer below with that synthetic token. Setting either identifier
enables signature, issuer, tenant, lifetime, audience and app identity checks
on REST requests. The default tenant is `mock-tenant`. Omitting the client
allows any local app in that tenant. SQL tokens and duplicate authorization
headers are refused. This tests local identity binding only. The simulator
uses a shared development signing key and does not model app registrations,
consent or workspace roles.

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
`connectionString`, create a restore point or set the
`creationPayload.parentWarehouseId` of a snapshot.

## Local SQL endpoint

Each Fabric service starts a TDS endpoint on an additional loopback port. The
warehouse `connectionString` route returns the current address and warehouse
GUID, so fetch it after each `stunt up`. TDS accepts only an app token minted by
the local Entra-style adapter for `https://database.windows.net/.default`.
The default connection string requires TLS and verifies the local server
certificate. Add `.stunt/ca/ca.pem` to the SQL driver's trust roots for this fixture. Do not set
`TrustServerCertificate=True`.

To exercise the explicitly isolated plaintext path, add
`tds_plaintext: true` under the Fabric service's `config`, then request
`GET .../warehouses/{id}/connectionString?transport=plaintext`. That address is
bound to loopback and accepts only clients that negotiate plaintext. The secure
listener rejects clients that explicitly disable encryption.

By default, the SQL endpoint accepts bounded, single-statement `SELECT` queries.
It uses a separate in-memory database for each warehouse, prunes deleted warehouses
on the next catalog lookup, and limits the service to 128 live
warehouse databases. Each result is limited to 1,000 rows and 4 MiB. The
database is empty until local table writes are explicitly enabled with
`tds_allow_writes: true` in the Fabric service config.
That setting permits ordinary table `CREATE`, `ALTER`, `DROP`, `INSERT`,
`UPDATE`, and `DELETE` statements. The local filter screens for extra statements,
file access, connection changes and cross-database references. Queries
have a 3 second execution deadline and a 16 KiB input limit. Numeric, boolean,
NULL and string values are returned with typed TDS metadata where supported.

For broader T-SQL evaluation, a local SQL Server sidecar can be selected with
the following settings.

```yaml
config:
  tds_allow_writes: true
  tds_backend_disposable: true
  tds_backend_warehouse_id: 00000000-0000-4000-8000-000000000001
  tds_backend_dsn_env: STUNT_FABRIC_TDS_DSN
```

Set `STUNT_FABRIC_TDS_DSN` in the process environment to a pinned local
`sqlserver://` DSN. It must use loopback TCP, target the configured warehouse
GUID database, and authenticate with a least-privilege SQL login for that one
pre-provisioned database. Stunt does not install, provision, or start SQL
Server, create databases, or accept any license. Only one warehouse ID can use the sidecar.
Use a login restricted to that database and its fixture tables. Give the login
read-only access when writes are disabled. The SQL filter covers a subset of
T-SQL syntax and cannot enforce database permissions. Use only trusted local
fixtures. Stopping Stunt leaves the sidecar data in place. Keep the SQL login out
of manifests and logs. A missing or unreachable sidecar fails closed.

LOGIN7 accepts the GUID or display name of a live warehouse. Each statement
rechecks the token and the original warehouse GUID, including on open
connections. Deleted warehouses and snapshots are refused. Private link and
guest tenant lookups return simulated metadata only.

The PRELOGIN and LOGIN7 parsing behavior is adapted from the Apache-2.0
licensed [fabric-emulator TDS package](https://github.com/calvinchengx/fabric-emulator);
the local SQL surface, listener lifecycle, TLS handling and token policy are
StuntAPI code. See [the TDS notice](../../internal/tds/NOTICE).

## Coverage

The [pinned Microsoft specifications](https://github.com/microsoft/fabric-rest-api-specs/tree/13c6764e0b2e213b8a3df5ce58b04bbff841aa56)
supply the [route inventory](../../conformance/surfaces/microsoft-fabric-style.json).
The [HTTP tests](../microsoft_fabric_style_test.go) exercise 30 of those 222
method and path pairs. Run `env -u GOROOT go test ./adapters -run '^TestFabric'` at the repository root.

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
The Go SQL Server driver is exercised against Stunt's TLS and plaintext TDS
listeners. The sidecar DSN guards are tested, but the suite does not install or
launch SQL Server; sidecar execution requires a separately provisioned local
instance.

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
  projects, convert formats, process `.platform` metadata or execute warehouse definitions.
  Restoring a point replaces the saved definition only.
- Snapshots store a parent ID and UTC timestamp. Delete snapshots before
  deleting their parent. Deletes are immediate even when `hardDelete` is absent.
  There is no recovery window or historical data validation.
- Pool, label and audit settings persist as metadata. The simulator does
  not enforce policies, allocate resources or produce audit events.
