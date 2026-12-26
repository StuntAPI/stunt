# Changelog

All notable changes to **stunt** are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Adapters

- **Microsoft Fabric Warehouse and tenant-specific Entra ID.** Discover a local
  workspace, manage warehouses and snapshots, and poll operations. Exercise
  tenant discovery, authorization codes and app tokens for the Fabric REST
  and SQL audiences. All identifiers and credentials are synthetic. No SQL
  server is provisioned.

- **fix(conformance): the scoreboard was dead code. `RUN_CONFORMANCE_SCOREBOARD`
  has never once written a file.** `TestMain` sat in `harness.go`, a regular
  `.go` file. `go test` only recognises `TestMain` in a `*_test.go` file: from a
  non-test file the function still compiles and the symbols exist, but the
  generated test main never references it and the linker dead-code-eliminates it.
  The suite reports `ok` either way, so nothing ever complained.

  Found by grepping the linked binary rather than trusting the run: the compiled
  package archive contained the probe 3 times, the linked test binary 0 times.

  Moved into `scoreboard_test.go`, where it is honoured. First working run
  produces **161** rows of runtime attestation.

- **feat(conformance): 80 of 241 published behaviours have no runtime
  attestation.** With the scoreboard alive, the gap is measurable. All 80 are
  Node-driven adapters: `bluesky`, `discord`, `github` (octokit), `slack`,
  `openai` and the rest. Every Go-driven adapter is fully attested —
  161 of 161. The Node suites run as a separate `bun test` process with no
  equivalent dump, so their published behaviour names are still derived from
  `// ===== name =====` section markers in source text, exactly as before.

  A skipped, renamed-without-running, or vacuous Node test therefore still
  publishes its behaviour name, which is the defect class this seam exists to
  catch. The Node equivalent is the remaining work and needs no Go changes.

- **feat(conformance): state which SDK languages are covered, and what a published
  version number means.** Two gaps in what the matrix told a reader.

  *Language coverage was never stated.* All 25 driven clients are a Go module or an
  npm package, but that was only inferable from a parenthetical inside the `SDK`
  tier bullet, and there was no `.net` / `csharp` / `dotnet` anywhere in the file. So
  for the 63 adapters with an empty `sdks` array, a reader could not tell "this
  provider ships no first-party client" from "a client exists and we never ran it" —
  the same ambiguity for `CONFORMANCE.md`, with fewer hints, since JSON gives an empty
  array and nothing else. `summary.sdk_languages` is now published and the preamble
  states the boundary explicitly. Both are derived from the SDK labels, never declared
  by hand.

  *`(floor)` was baked into the version string.* `sdks[].version` was
  `"22.6.2 (floor)"`, so every consumer had to know the convention and strip it before
  comparing or sorting — and silently misbehaved if it did not. Version and meaning are
  now separate fields:

  ```json
  {"label": "stripe-node",  "version": "22.6.2", "constraint": "floor"}
  {"label": "stripe-go/v86", "version": "v86.3.0", "constraint": "pinned"}
  ```

  The asymmetry was real and load-bearing: 10 labels are pinned `go.mod` entries and 15
  are declared npm minimums that may resolve higher at install. Nothing said so.

  **Breaking:** the `version` field no longer carries the suffix. Nothing in this repo
  consumes it outside `genmatrix`, so the blast radius is external consumers.

  `CONFORMANCE.md` keeps rendering `(floor)` — from `Display()`, which reads the
  constraint rather than parsing it back out of a string — so the table and the 10
  surface-provenance strings that include it are byte-identical to before. The
  regeneration is deterministic: two consecutive runs produce identical bytes.

- **docs: bring AGENTS.md up to date with the CLI.** The file claimed to be a
  "complete, accurate reference" mirroring `stunt llm`. It covered 18 of the 24 real
  commands and the claim was backwards — `stunt llm` prints a subset, so this file is
  the more complete of the two. Added `ui`, `ps`, `stop`, `reset`, `completion`, and the
  `adapter remove|update|import` subcommands, plus a new section for the
  `requests` / `replay` / `state` / `snapshot` inspection loop, which was entirely
  undocumented. That loop is the scripted path to reproducing a bug against a live
  server, so its absence was the costly part of the gap.

  The header now says plainly that neither file is generated or checked, and that
  `--help` wins where they disagree — nothing in the justfile or CI references
  AGENTS.md, so this drift accumulated unnoticed.

  Every added command and flag was checked against the built binary. One claim was
  wrong on the first pass and is corrected in the table: `stunt replay` prints the
  fresh status and body, it does not diff against the captured response.

- **docs: correct the recorded .NET tier status.** The "Not built yet" entry in
  CONTRIBUTING.md described the .NET conformance tier as abandoned because a gate
  written in Go sits inside the trust boundary of the repository it guards. That
  reasoning belongs to the separate coverage-ratchet artifact — it appears in none
  of the .NET charter, design, or ledger. The .NET work was neither accepted nor
  abandoned: it is **deferred**, closed at 5/6/4/6 after two rounds by four seats
  tripped a stop rule on a flat high-severity count and recurring failure classes.

  The real blockers are recorded now: evidence derived from source text rather
  than attested at runtime, .NET SDKs auto-discovering ambient credentials and
  signing to real endpoints silently, and no dependency lockfile. The entry also
  carries forward the unverified premise that roughly 40–46 of the 99 adapters
  have a first-party .NET client — a count that was never produced — and the
  prerequisite the review named: attesting the existing Go and Node rows, which
  needs no .NET suite.

- **test(blob): stop the append cost test from reporting on the machine.**
  `TestAppendIsLinearPerChunk` compared the wall-clock cost of the first half of
  200 appends against the second half and failed above a 2x ratio. Under
  `go test ./...` the runner executes packages in parallel, so the load lands
  unevenly across the two windows and the ratio measured CPU scheduling rather
  than append cost: it failed about 1 run in 4 on both go1.23.3 and go1.27.1, and
  passed whenever the package ran alone.

  It now asserts the contract deterministically — each append grows the blob by
  exactly one chunk and reports the authoritative total, over 200 appends. No
  timing, so it cannot depend on machine speed or load.

  The O(1)-per-chunk *cost* claim is no longer asserted here, and that is a real
  loss of coverage rather than a fix. Three repairs were measured before giving
  up on it (first-quarter normalisation, max/min across quarters, least-squares
  fitted trend); the best separated the cases cleanly when unloaded but still
  failed under parallel execution, because a correct implementation then shows
  monotonic-looking growth of its own:

  ```
  -p 1 (serial)     0 failures over 6 full-suite runs
  -p 8 (parallel)  12 failure lines over 6 full-suite runs
                     correct impl            growth 3.95
                     read-modify-write mutant growth 4.20 .. 5.15
  ```

  Those overlap, so no wall-clock threshold separates a quadratic regression from
  CPU starvation. Closing the gap properly needs a non-timing signal — an
  injectable open seam on `Store` to count content bytes read — which is a
  production change and deliberately not smuggled into a test fix. The rationale
  is recorded on the test.

- **build: Go 1.23.3 → 1.27.1 everywhere.** New `.mise.toml` pins the repo-local
  toolchain, all three workflows move to `go-version: "1.27.1"`, and both `go.mod`
  files move to `go 1.27.1`.

  `conformance/go.mod` had to move with the root: it carries
  `replace stuntapi.com/stunt => ../`, so raising the root's floor makes the
  conformance module refuse to build until its own floor matches.

  This also retires the `GOTOOLCHAIN` auto-upgrade that `conformance` needed —
  `golang.org/x/oauth2` v0.37.0 requires go >= 1.26.0, so the module's floor was
  1.26.0 while CI installed 1.23.3 and upgraded transparently at test time. Local
  and CI now resolve the same toolchain.

- **fix(conformance): approve the gated run so a dependency bump can merge.**
  The regeneration workflow commits with `GITHUB_TOKEN`, and GitHub starts no
  workflow from such a push — so the regenerated commit is never gated and a bump
  sits red forever. The workflow now approves the `pull_request` run that the push
  parks in `action_required`, which is the only run reporting the required check
  on that commit. Verified on #129: `BLOCKED` -> `CLEAN` -> merged.

  This replaces the `workflow_dispatch` approach from #139, which does not work
  and fails quietly. A dispatched run reports the same check name, and branch
  protection matches required checks by name and takes the latest — so the stale
  cancelled run outranks a green dispatch and the PR stays blocked while its gate
  reports success. `workflow_dispatch` has been removed from `ci.yml` again.

  Two details the approval depends on, both found by running it against real bumps
  rather than reasoning about it:

  - It must filter on the **post-push** head, read back from the remote. `$GITHUB_SHA`
    is the pre-push commit, and no gated run ever exists on it, so every bump
    deadlocks.
  - It must run **only when a regeneration commit was actually pushed**. A bump
    that changes no published artifact makes no commit, and the ordinary
    `pull_request` run then needs no approval — looking for a gated run there
    fails the job on a PR whose gate is already green.

- **fix(conformance): download the Go SDK modules before regenerating.** The
  regeneration workflow jumped straight to `conformance-matrix`, which reads the
  Go SDKs' route tables out of the module cache. `go list -m` returns an empty
  string — not an error — for a required-but-undownloaded module, so `genmatrix`
  failed with "not downloaded — run `just conformance` first". Running the suite
  first does not help: those tests skip when the module is missing, so they never
  trigger the download. Only `go mod download` does. Any bump touching a Google
  SDK hit this — verified on #125 (`google.golang.org/api`). CI was unaffected
  only because it runs `just conformance` before the freshness gate; the
  regeneration workflow has no such step.

- **chore(conformance): restore cloudflare-go to v0.117.0.** A v0.119.0 bump was
  introduced into #129 as scaffolding while diagnosing the regeneration gate and
  rode along in its squash. Reverted here, with `CONFORMANCE.md` and
  `conformance/matrix.json` regenerated to match.

- **fix(conformance): the Node harness no longer falls back to `stunt` on PATH.**
  `bootAdapter` defaulted `STUNT_BIN` to `stunt`, so running `bun test` directly
  tested whatever binary happened to be installed. A stale Homebrew build answered
  `500` on a route this commit serves, and it read as a live adapter bug. The
  binary the suites run is part of what the matrix publishes, so it is now
  required rather than defaulted, and the error names `just conformance-node`.

- **docs: record the conformance matrix's limits and the deferred work.**
  CONTRIBUTING.md now states what the generated matrix does and does not claim —
  that it is derived from source text rather than test results, that a skipped
  test still publishes its name — and that `missing:` / `deviations:` bullets are
  a coverage record rather than a verification claim. It also records the three
  deliberately-unbuilt pieces (.NET tier, GCS and Cosmos adapters, coverage
  ratchet) so their absence is legible rather than looking like an oversight.

  The .NET entry also records why it was abandoned: three review rounds each found
  that a gate implemented in Go inside the repository it guards sits inside the
  trust boundary, because a pull request can edit it.

- **fix(conformance): the VM tier was derived from a file existing, not from
  published evidence.** `genmatrix` set an adapter's VM tier from
  `os.Stat(adapters/<id>_style_test.go)`, so a suite file carrying a single
  `// =====` marker, or none at all, published `verification: VM` with nothing
  behind it and pushed the tier counters up. The tier is now derived from the
  published behavior names.

  This corrects one live claim: `google-cloudtasks-style` published VM
  verification with **zero** behaviors. It does have 20 engine-level tests with
  real assertions, but no `// =====` markers, so it published nothing — the tier
  drop reflects an authoring gap, not missing tests. `vm_only 60 -> 59`,
  `boot 3 -> 4`.

- **fix(conformance): the `add-reaction` Discord behavior was published as
  verified while asserting nothing.** `discord.test.ts` discarded the result of
  the reaction PUT and had no `expect` on it, so CONFORMANCE.md carried
  "add-reaction is the real PUT and returns 204" as an SDK-verified behavior that
  no assertion checked. It now asserts the SDK returned a zero-length body,
  which combined with the SDK throwing on non-2xx pins the status to 204.

- **test(conformance): guard the vendored provider route tables against shrinking.**
  `conformance/surfaces/*.json` carried no size check, so trimming
  `adyen-style.json` from 39 routes to 2 left it loadable and republished
  coverage as 23% → 50%, while 30 real routes silently reclassified from
  "documented not-implemented" to "not part of the API". The denominator behind
  every coverage percentage was the easiest quantity in the repo to move.

  `TestCommittedSurfacesDoNotShrink` pins a floor per artifact plus a total. They
  are floors, not exact counts, so a re-fetch that adds routes — the normal result
  of a spec refresh — needs no edit; only a shrink does, which is the point.

- **build: SDK dependency bumps now arrive as green pull requests.** Added
  dependabot for the nested `conformance` Go module and the Node suite, a
  workflow that regenerates `CONFORMANCE.md` / `conformance/matrix.json` after a
  bump, and auto-merge gated on the required `just ci` check.

  Regeneration is the load-bearing part: genmatrix reads SDK versions out of
  those manifests and publishes them as the version each adapter was verified
  against, so every bump invalidated a generated file and the freshness gate
  failed the PR on arrival.

  Repository settings to match: auto-merge and branch deletion enabled, and
  merge-commit and rebase disabled so squash is the only merge path — a control
  whose durability depends on which button the author pressed is not a control.

- **fix(adapter): aws-s3-style: a bucket name holding a control byte created the
  bucket but broke the connection.** `Location` echoed the name raw, and a header
  value containing a raw C0 byte or DEL is not parseable — Go's HTTP client
  aborts with `malformed MIME header line` before the caller sees a status. The
  name is now percent-encoded into the `Location` URI-reference, which also makes
  non-ASCII and space-containing names correct rather than merely tolerated.

- **fix(adapter): azure-storage-style: Put Blob answered `Content-MD5: ""`.** An
  empty value is neither the digest nor an absent header, so an SDK reading it
  either fails to parse it or compares against nothing. It is now the base64 MD5
  of the blob just stored, matching the two block-staging operations.

- **fix(adapter): a non-ASCII byte in a bucket name, key, or query value
  returned HTTP 500 in every SigV4 adapter** (`aws-s3-style`, `aws-iam-sts-style`,
  `dynamodb-style`, `sqs-style`). Building the SigV4 canonical URI read each
  path byte with `ord()`, which returns U+FFFD for a lone byte >= 0x80 because a
  single byte is not valid UTF-8, so the real byte value was lost and the hex
  table was indexed at 4095. This included keys that are perfectly valid UTF-8 —
  `café.txt` was enough to trigger it. The encoder now looks the byte up in a
  table built at load from a base64 blob, which is how a Starlark handler can
  read a raw byte at all.
- **fix(adapter): aws-s3-style: `encoding-type=url` encoded non-ASCII keys as
  the replacement character.** The same `ord()` misread made every non-ASCII key
  come back as the three bytes of U+FFFD instead of its own, silently rather
  than loudly.

- **fix(adapter): azure-storage-style: `Content-MD5` carried base64 SHA-256, and
  Put Block List hashed the wrong bytes.** It is now the base64 MD5 that Azure
  specifies, over the block for Put Block and over the request body for Put
  Block List, which real Azure documents explicitly as "the list of blocks and
  not the content of the blob itself". The previous code hashed the assembled
  blob. The stated reason for the old behavior — that the crypto module has no
  MD5 — was never true.
- **BREAKING (test double): emailoctopus-style contact ids are now the MD5 of
  the lowercased email address**, not a truncated SHA-256. EmailOctopus documents
  `contact_id` as "the ID of the contact, or an MD5 hash of the lowercase version
  of the contact's email address", so a caller holding only an address computes
  that hash and sends it. With the old derivation that documented request form
  matched no contact and returned 404. The adapter previously claimed to deviate
  because the crypto module had no MD5, which was never true.
  Run `stunt clean` (or `stunt reset <service>`, using the service name from
  your manifest) after upgrading if any test or fixture pins a contact id.
- **fix(adapter): aws-s3-style: deleting a bucket with an in-progress multipart
  upload returned 204.** The upload row and its part blobs survived, leaving an
  upload that `ListParts` could still list but that `AbortMultipartUpload`,
  `CompleteMultipartUpload`, and `UploadPart` all rejected with
  `404 NoSuchBucket`. It now returns `409 BucketNotEmpty`. This is
  **stricter than AWS documents for general-purpose buckets.** AWS documents
  the MPU-blocks-delete rule only for directory buckets, where it is enforced;
  for general-purpose buckets it states only that all objects must be deleted,
  and the "Emptying a general purpose bucket" guide recommends clearing
  incomplete uploads as a storage-cost measure rather than as a deletion
  precondition. It does not document what DeleteBucket does with an upload in
  progress, so refusing the delete is an inference there — but it is the safe
  one, because the alternative leaves an upload that can be listed but never
  resolved. A teardown helper that deletes a bucket after an abandoned upload
  will now get a 409.
- **fix(adapter): aws-s3-style: unimplemented subresources return
  `501 NotImplemented`** instead of falling through to the object operation on
  the same route. On the bucket, a fall-through answered `200` with a
  `ListBucketResult`; worse, `PUT /{bucket}?versioning` **created a bucket**
  and `DELETE /{bucket}?tagging` **deleted one**, while real S3 applies those
  subresources to the bucket's configuration and leaves it in place. On an
  object, `PUT /{bucket}/{key}?tagging` **overwrote the content** and
  `DELETE /{bucket}/{key}?tagging` **deleted the object**, while real
  `PutObjectTagging` and `DeleteObjectTagging` only change tags. Bucket `PUT`
  and `DELETE` now reject any query parameter outright, since real S3 takes
  none on those routes; the read route uses a denylist. Both comparisons are
  case-insensitive apart from the SigV4 presigned-auth parameters, which are
  exempt because they authenticate the request rather than select a subresource.
  The value of `x-id` must name an operation the adapter
  actually routes: `PUT /{bucket}/{key}?x-id=CopyObject` and
  `?x-id=RestoreObject` previously reached PutObject and mutated the object
  behind an operation this adapter does not implement.
- **fix(adapter): aws-s3-style: `PUT /{bucket}/{key}?partNumber=N` without an
  `uploadId` overwrote the object.** Real S3 answers `400 InvalidRequest`;
  `partNumber` only selects `UploadPart` alongside `uploadId`.

**Upgrade note:** state written before the delete guard may contain multipart
uploads belonging to buckets that were already deleted. Such a bucket name is
blocked on `DELETE` after recreation, and the upload is only reachable with its
`uploadId`. `stunt reset aws-s3-style` clears the service state if a bucket
deletion is unexpectedly refused. The same applies to new state:
`ListMultipartUploads` is not implemented, so a client that loses an
`uploadId` has no route to find the upload blocking a delete.

- **BREAKING (test double): aws-s3-style ETags are now real MD5.**
  Single-object and part ETags are the MD5 hex of the verbatim bytes and
  multipart objects use `md5(concat part-md5 binaries)-N`, like real S3.
  Fixtures pinning the old 64-hex SHA-256 ETags must be regenerated; abort
  and re-upload any in-flight multipart upload, since
  `CompleteMultipartUpload` rejects mixed old and new part ETags with
  `400 InvalidPart`. MD5 is a compat checksum here, never auth or integrity.
- **aws-s3-style: conditional requests.** `GET`/`HEAD` honor `If-Match`,
  `If-None-Match`, `If-Modified-Since`, and `If-Unmodified-Since`, returning
  `304` or `412`; `PUT`/`DELETE` honor the ETag conditions.
- **aws-s3-style: user metadata.** `x-amz-meta-*` request headers are stored
  with the object and echoed on GET/HEAD, with control-byte and 2 KB total
  validation.

### Engine

- **Response headers keep the adapter's casing.** `x-amz-meta-*` is emitted
  lowercase, as real S3 does, instead of Go's canonical form.
- **aws-chunked request bodies are decoded before dispatch.** SigV4 streaming
  uploads from AWS SDKs store the object bytes instead of the chunk framing.

## [0.52.0] — 2026-08-24

The conformance campaign: every real API adapter now carries a real test
suite — 36 driven by official provider SDKs through the real stunt binary,
59 by engine-level suites executing the adapters' actual Starlark handlers
(2 overlap). 95 of 98 adapters; the remaining 3 are the zero-route demos.
109 → 231 SDK checks, plus 1,079 named VM behaviors, all published in the
generated CONFORMANCE.md and on stuntapi.com/conformance.

### Conformance

- **SDK wave 5–11 — 16 more official-SDK suites.** slack, plaid, hubspot,
  square, openai, resend, discord (@discordjs/rest), jsforce, node-zendesk,
  jira.js, the google-api-go-client family (gmail, calendar, drive, sheets,
  tasks, admin, youtube, ga4, searchconsole, apps-script, docs, IAM),
  @microsoft/microsoft-graph-client (Graph + entra-id), cloudflare-go,
  @atproto/api, and go-ethereum. Each suite drives the provider's own
  client — its serialization, signing, and client-side validation — at a
  booted adapter and asserts business outcomes: full OAuth2 code flows
  with WebCrypto/JWKS verification of the minted tokens, SDK pagination
  walking, provider error envelopes decoded through the client's types.
- **VM waves 12–15 — 59 engine-level suites.** Handler-level tests for
  every remaining adapter, from servicenow to signin-with-apple (whose
  ES256 id_tokens verify against the adapter-served JWKS with real
  ecdsa.Verify). Behaviors are named by `// =====` markers in the suites
  and harvested into the matrix automatically.
- **~145 adapter fidelity fixes the suites forced.** The standouts:
  avalara computed zero tax on its own documented SDK decimal-string
  requests; firebase's runQuery crashed on any array/map field (recursive
  helper vs the VM's recursion ban); cloudkit's every record delete 500'd;
  smartbill payments registered with a JSON number were invisible;
  printify priced quantity 2 as quantity 1 and leaked its webhook signing
  secret on GET; photos let any authenticated user read and delete another
  user's albums; twitter stamped every tweet with a constant created_at;
  hn's ask/show lists returned every story; tenderly rendered zero values
  as 0x1; pinata's CIDs are now real CIDv0 multihashes; dropbox re-uploads
  forked the path and now honor the full write-mode contract. OAuth
  authorization codes now survive a failed client-mismatch exchange in
  every adapter that mints them.
- **The matrix updates itself.** Coverage is derived, not curated: the
  route tables embedded in the pinned SDKs (Google's Discovery docs ship
  inside google.golang.org/api) and vendored official specs — OpenAPI,
  AWS botocore models, Dropbox Stone, Bluesky Lexicons — diff against the
  adapter manifests to produce per-adapter real-API coverage percentages
  (45 adapters), network-free and enforced fresh by CI. Every endpoint
  also carries statically-derived behavior tags (reads body? gates auth?
  paginates?) clearly labeled as analysis, not verification.
- **`just ci-full`** runs the exact GitHub CI job locally — including the
  conformance suites and the generated-artifact freshness gate.

### Adapters

- google-admin seeds insert-once (create-first clients see the seeded
  directory); zendesk serves the canonical .json paths first; jira speaks
  the v2 aliases and enhanced-search; salesforce echoes the request host
  in instance_url across all grants; bluesky CIDs are real CIDv1;
  marketo auth failures use the real 403/601 shape; netsuite's SuiteQL
  envelope carries hasMore/offset/totalResults; linkedin resolves post
  authors correctly and rejects forged comment actors.

### Fixed

- Engine test-hygiene round: response bodies closed in the
  signin-with-apple and sendgrid suites; two leaked httptest connections.
- CI: the conformance-matrix freshness gate now also covers
  conformance/matrix.json consumed by stuntapi.com.

## [0.51.0] — 2026-08-21

### Engine

- **Profiles — runtime-activatable behavior bundles.** Named behavior
  modes, all declarative, activatable while the server runs (runtime-only:
  a restart resets the world). Three layers sharing one activation name:
  rule bundles declared per service in stunt.yaml (`profiles:`) whose
  active rules run as a **pre-dispatch override** (they intercept
  handler-backed routes — "make this dependency flake" finally reaches
  `/v1/charges`; base rules remain fallback-only), modes authored by
  adapters in adapter.yaml (handlers branch on `profile_active()`; sqs-style
  ships `throttled`: alternate ReceiveMessage calls return empty,
  deterministic by counter parity), and global presets
  (`profiles: {launch-day: {set: {service: profile}}}`) assigning profiles
  across services in one activation. Bare-name activation resolves a
  preset first, else a name exactly one service defines; ambiguity and
  unknown names error descriptively, listing everything available.

### CLI

- **`stunt profile list|show|activate|deactivate` + `stunt up --profile`.**
  The profile commands talk to the running server's dashboard (same
  --url/--token resolution as `stunt requests`); `--profile` sets a
  boot-time default that fails loudly before binding ports on a typo.

### Dashboard

- **Profiles panel + `GET/POST /api/profile`.** Preset buttons and
  per-service selects (token-guarded like every dashboard endpoint; the
  token never appears in payloads).

### Starlark handler API

- **`profile_active()` builtin.** Returns this service's active profile
  name (or `None`) so handlers codify adapter-authored behavior modes.

### Fixed

- **Stale embedded-adapter extractions shadowed every upgrade.** The
  adapter cache treated an extracted embedded adapter as immutable, so a
  user who had run an older binary kept its adapters forever. Each
  extraction is now stamped with a content fingerprint of the binary's
  embedded copy and refreshed on mismatch (caches from older binaries
  refresh once on first use). Found live while verifying this release.


## [0.51.2] — 2026-08-22

### Testing

- **SDK conformance wave 4 — aws-sdk-go-v2 against the new AWS adapters.**
  14 capabilities, all through genuine SigV4 and the SDKs' own serialization:
  - **dynamodb-style** — CreateTable, typed Put/Get round-trip (S/N/BOOL/SS),
    `UpdateItem` SET+ADD with exact decimal arithmetic (10 + 0.5 → `"10.5"`),
    ConditionExpression → typed `ConditionalCheckFailedException`, Query
    numeric sort-key ordering (1, 2, 10 — not lexicographic), BETWEEN +
    `ScanIndexForward=false`, Scan + FilterExpression, typed
    `ResourceNotFoundException`.
  - **sqs-style** — queue lifecycle, send/receive with client-validated
    checksums, visibility hide → expire → redeliver, delete-by-receipt-handle,
    batch correlation, typed `QueueDoesNotExist` — with middleware asserting
    the SDK targets the adapter instance, not the regional endpoint.

### Engine

- **`crypto.md5(data, encoding?)`** — protocol CHECKSUMS only (never
  signatures; documented as such). Unblocked by, and required for, the fix
  below.

### Adapters

- **sqs-style: `MD5OfMessageBody` is now the REAL MD5.** The SDK
  conformance suite exposed that provider SDKs validate it client-side and
  hard-fail on the previously documented SHA-256 stand-in — the genuine
  aws-sdk-go-v2 client simply rejected our responses. `MD5OfMessageAttributes`
  is omitted (the compound length-prefixed encoding is not reproduced; SDKs
  skip validation on a missing field — verified against sqs@v1.46.7).
  Transport docs corrected: boto3 resolves the queue URL as the endpoint;
  the aws Go SDK always targets `POST /` with `QueueUrl` in the body.

## [0.51.1] — 2026-08-22

### Fixed (audit hardening round — the v0.51.0 build predates it)

The published v0.51.0 artifacts were built from a tree without the
hardening merge despite its tag; this release ships them for real.
### Fixed (audit hardening round)

- **`behavior: timeout` now actually drops the connection.** The request-log
  wrapper broke the hijack chain (`statusRecorder` type-asserted its
  immediate inner writer, which implements only `Unwrap`), so every timeout
  silently degraded to a clean 504. Hijack now delegates through
  `http.NewResponseController`.
- **`stunt plan` no longer emits one bogus `undefined: clock` warning per
  handler** (158 on stripe-style): plan-time builtin compilation now
  includes the clock module.
- **Services' `when.chance` streams are independent.** The rules RNG used
  the raw manifest seed, making every service's chance rules produce the
  identical sequence (perfectly correlated failures). The seed is now salted
  per service; the determinism contract is documented in AGENTS.md.
- **A second manifest in the same directory can no longer hijack
  `stunt down`/`stunt profile`.** Runtime files and registry entries store
  absolute manifest paths, and commands refuse a runtime file written by a
  different manifest (previously `stunt down` could kill the WRONG server
  and report success).
- **`--token` is honored without `--url`** (a wrong token used to silently
  succeed against the runtime file's token).
- **`POST /api/profile` validates its payload**: unknown fields, missing or
  null `name` are 400s — a typo'd key previously returned 200 while
  deactivating everything.
- `stunt adapter lint` now loads the adapter manifest (bad profile names,
  malformed handlers fail at lint instead of boot) and warns on declared
  behavior modes no script ever reads.
- `stunt profile list --json` emits `[]` (never `null`); manifest profile
  names enforce `[a-z0-9][a-z0-9-]{0,31}`; the runtime-only contract is
  printed at activation and in the `--profile` boot banner; profiles docs
  gained copy-pasteable YAML, the WS/GraphQL caveat, the determinism
  contract, and an `/api/profile` section in docs/dashboard.md.

## [0.50.0] — 2026-08-21

### Adapters

- **Three new adapters for the local-prototyping surface — auth, queues,
  and a datastore over HTTP: `auth0-style`, `sqs-style`, `dynamodb-style`
  (95 → 98 reference adapters).**
  - **`auth0-style`** — the OIDC authentication domain (discovery, JWKS,
    `authorize` code flow, `token` code/refresh/client-credentials grants,
    `userinfo`, `revoke`, `dbconnections/signup`) plus Management API v2
    users + roles CRUD. Tokens are real RS256 over a fixed synthetic
    keypair embedded in the adapter (the JWKS endpoint serves the public
    half); inbound Bearers are verified for real (`crypto.rsa_verify`,
    exp/iss checked, clock-aware).
  - **`sqs-style`** — the SQS JSON protocol (`X-Amz-Target: AmazonSQS.*`):
    all 14 operations over both transports (endpoint-addressed `POST /`
    and queue-URL-addressed `POST /<queue>`), per-queue visibility
    timeout driven by the engine clock (receive → in-flight → timeout →
    redelivery with `ApproximateReceiveCount`), batches with partial
    failure, and the real one-per-60s purge window. SigV4 is verified
    for real (service `sqs`, same documented synthetic credentials as
    aws-s3-style).
  - **`dynamodb-style`** — the DynamoDB JSON protocol (all 12 operations):
    table CRUD, typed item CRUD, `Query`/`Scan` with sort-key ordering and
    keyset pagination, batches, and a documented expression subset —
    KeyCondition/Filter/Condition comparisons, `begins_with`, `BETWEEN`,
    `attribute_exists`, Update `SET`/`REMOVE`/`ADD` with exact decimal
    arithmetic; `OR`/`NOT`/nested paths answer a named `ValidationException`.
    SigV4 verified for real (service `dynamodb`).
  - Each ships a Go test suite driving the scripts directly over a shared
    store (`adapters/{auth0,sqs,dynamodb}_style_test.go`); auth0 and sqs
    use the virtual clock to test expiry/visibility semantics without
    sleeping.

### Fixed

- **`stunt demo --port` was silently ignored** — the demo served on an
  OS-assigned port regardless of the flag (it used the test-serving path,
  which always binds free ports). A requested port is now served exactly or
  the command fails loudly, via the new `engine.ServeAtBasePorts`. Found
  while scripting the README demo GIF, which needs a deterministic port.

## [0.49.0] — 2026-08-18

### Testing

- **SDK conformance wave 3 — the Node SDKs, via bun.** New suites under
  `conformance/node/` (`just conformance-node`; bun added to CI) that
  boot the **real `stunt` binary** — `stunt up`, runtime file, ports —
  so they double as end-to-end tests of the CLI itself:
  - **stripe-node** — typed creates, `autoPagingEach` walking
    `has_more`, PaymentIntent confirm, and webhook verification through
    the SDK's `constructEventAsync` HMAC validator (signature verifies,
    `data.object` parses, tampered payloads rejected).
  - **octokit** — issue CRUD and `octokit.paginate` following the
    adapter's `Link` headers page by page.
  - **twilio-node** — the message lifecycle driven by SDK fetches
    (`queued → sent/delivered`), the `+15005550001` magic number →
    `failed`, and status callbacks verified by twilio-node's own
    `validateRequest`.

### Adapters

- **github-style's `Link` pagination headers pointed at the real
  `api.github.com`** — hardcoded absolute URLs. Clients that follow the
  header (`octokit.paginate`) were sent to the real GitHub and 401'd;
  go-github survived only because it parses the page params without
  following the URL. Link targets are now built from the serving host
  (`req["host"]`), which is also what a real GitHub Enterprise does.
- Known-environment note (documented in the suite): under bun,
  stripe-node's fetch layer intermittently drops the `url` form param
  when it names a live same-process listener — the webhook registration
  in the Node suite goes via a raw POST; everything else is SDK-driven.

## [0.48.0] — 2026-08-17

### Testing

- **SDK conformance wave 2 — three more official/standard SDKs, 17 new
  checks (36 across six SDK families).**
  - **twilio-go** — message create, the `queued → sent → delivered`
    lifecycle driven by SDK Fetch polling, the `+15005550001` magic
    invalid-number → `failed` trigger, list filters, and status-callback
    webhooks verified against Twilio's documented HMAC-SHA1 formula.
  - **go-shopify** (bold-commerce, the standard Go client) — webhook
    registration, order creates, `page_info` cursor pagination through
    the SDK's `NextPageOptions` Link-header walking, and deliveries
    verified by the SDK's own `VerifyWebhookRequest` HMAC validator.
  - **google-api-go-client / x/oauth2** — the full authorization-code
    exchange, refresh with rotation, userinfo, and the marquee:
    **`idtoken.Validate` — Google's own RS256+JWKS verifier — accepting
    the adapter-minted id_token against the adapter-served
    `/oauth2/v3/certs`.**

### Adapters

- Wave-2 findings, all fixed:
  - **twilio-style's mock auth token contained underscores** — real
    Twilio tokens are 32-char alphanumeric, and official SDKs validate
    that client-side, rejecting the credentials before any request. The
    documented token is now `feed0000face1111beef2222cafe3333` (update
    any hardcoded credential).
  - **twilio-style versioned its API `/2010-06-01/`** — the real API
    (and every SDK) uses `/2010-04-01/`. All routes renamed.
  - **twilio-style status callbacks delivered the stunt envelope, not
    Twilio's callback shape.** Real Twilio POSTs the message resource as
    form parameters signed with
    `base64(HMAC-SHA1(token, url + sorted key/value pairs))`; the
    adapter now delivers exactly that (via `events_emit_raw`), so real
    receivers — and Twilio's documented validation — verify out of the
    box. The lifecycle engine test now verifies every callback's
    signature.
  - **shopify-style rendered webhook ids, embedded customer ids,
    fulfillment/transaction ids, and variant ids as JSON strings** —
    Shopify ids are numeric; typed SDKs (`go-shopify`) reject the
    response outright. The id coercion is total over the shapes an id
    can take (stored string, JSON int, JSON float) — the first cut
    crashed on numeric customer ids, 500ing the most common Shopify
    create pattern and poisoning later order lists (caught in review,
    pinned by the embedded-customer conformance check).
  - **google-style's token endpoint rejected HTTP Basic client
    credentials** (RFC 6749 §2.3.1) — the default style of
    `golang.org/x/oauth2` and the Google SDKs. The first attempt also
    burned the single-use code, so the library's retry could never
    succeed. Both grant types now accept Basic or form credentials.

## [0.47.0] — 2026-08-17

### Testing

- **SDK conformance harness — real provider SDKs against the adapters.**
  A new nested Go module (`conformance/`, wired into CI via
  `just conformance`) boots stunt adapters and drives them with the
  official SDKs, asserting business outcomes rather than wire shapes:
  - **stripe-go** (customer create with form+bracket bodies, PaymentIntent
    create+confirm → succeeded, SDK-iterator pagination walking
    `has_more`, and webhook verification through the SDK's own
    `ConstructEvent` HMAC validator — signature verifies AND
    `data.object` parses).
  - **aws-sdk-go-v2** — STS `GetCallerIdentity`/`AssumeRole` with REAL
    SigV4 signatures from the documented synthetic credentials, and the
    full S3 lifecycle (CreateBucket, PutObject binary body, byte-exact
    GetObject incl. non-UTF-8, HeadObject, the ListObjectsV2 paginator
    following continuations, DeleteObject) over path-style addressing.
  - **go-github** — issue CRUD on the seeded repo, `Link`-header
    pagination through `resp.NextPage`, comments, and state transitions.
  - First-run findings, all fixed: **stripe PaymentIntents returned
    `amount` as a JSON string** (typed SDKs reject it — real Stripe
    returns money fields as numbers; coerced at create and render); the
    **router had no greedy path params**, so S3 keys containing slashes
    (`photos/2024/a.jpg`) 404'd — a terminal `{key+}` segment now
    captures the remaining path verbatim and the S3 object routes use
    it; and **S3 XML `LastModified` rendered as `...T05Z.000Z`**
    (millis appended after the zone), which the AWS SDK's time parser
    rejects — now `...T05.000Z` like real S3.

### Engine

- **Greedy route params (`{name+}`).** A route pattern whose last
  segment is `{key+}` captures the rest of the URL-decoded path, slashes
  included (outer slashes trimmed, so `dir/` and `dir` address the same
  key) — the object-key shape S3-style providers need. Whole-segment
  `{name}` and embedded `prefix{p}suffix` matching are unchanged.

## [0.46.0] — 2026-08-17

### Adapters

- **JSON-null required-field bypass closed — 114 sites across 65
  adapters.** Starlark decodes JSON `null` to `None` and `None == ""` is
  `False`, so `V = body.get(k, "")` + `if V == "": return 400` **passed**
  a `{"username": null}` body: the null was stored and echoed where every
  real API rejects the request. (The one class the v0.45.0 fuzz invariant
  cannot see — it manifests as a wrong 200, not a 500.) Extractions are
  now null-coercing (`V = body.get(k) or ""`) at every paired
  extraction+guard site lacking its own None/type check, plus the
  inline-guard shape (`body.get(k, "") == ""`) the pairing pass missed:
  salesforce upsert/composite Name (create and upsert now agree),
  powerplatform dataverse accountid (a null skipped id autogeneration
  and then crashed the Location header), the stripe subscription
  discount guard, and square refunds (a null payment_id crashed the 404
  error path itself). Pinned by `TestAWSCognitoStyleAdapter`: SignUp
  with `Username: null` → 400 `InvalidParameterException`.

## [0.45.0] — 2026-08-17

### CI

- **`just` is installed from crates.io in CI and Release workflows** —
  casey/just's GitHub releases became unresolvable by
  `extractions/setup-just` mid-release (even `latest` failed), which
  broke every CI run regardless of the code. The workflows now use
  `dtolnay/rust-toolchain` + `cargo install just --version 1.39.0
  --locked` — the same version the pin named, sourced independently of
  GitHub releases. Revert to the setup action when upstream heals.

### Testing

- **Fuzz testing for the engine and every adapter.** Go-native fuzz
  targets plus a deterministic all-adapter safety sweep now guard the one
  invariant a mock must uphold: **client input never produces a 5xx**
  (Starlark has no try/except, so any builtin raise on attacker-shaped
  input is an unhandled 500; real APIs answer bad input with 4xx).
  - `TestAdapterInputSafety` drives every reference adapter's routes
    with adversarial-but-deterministic requests — garbage path params
    (negative/huge/unicode), JSON-null and malformed bodies, batch
    arrays, bracket-form bodies, garbage auth, and ~30 cursor/limit
    query param names (case-sensitive variants included) poisoned at
    once. Note the sweep runs with garbage auth, so for auth-gated
    adapters it proves the gate itself never 5xxs; deep post-auth paths
    get their coverage from the curated fuzz target.
  - `FuzzMatchRoute` / `FuzzParseFormBody` (router + bracket-form
    parser), `FuzzParseMultipart` (the multipart decoder's total-
    contract), `FuzzValidateHeader` (webhook header injection), and
    `FuzzAdapterRequests` (coverage-guided full-dispatch fuzzing —
    method, path, query, and body — over a curated adapter set: stripe,
    cloudflare-D1, salesforce-SOQL, powerplatform-OData, emailoctopus,
    eth-jsonrpc, shopify).
  - Fuzz seed corpora run in plain `go test` forever; `just fuzz` runs
    coverage-guided rounds locally (found inputs land in
    `testdata/fuzz/` — commit them).
  - **First-run findings, all fixed:** `paginate` raised on invalid
    cursors (a tampered token 500'd — now returns `(None, None)` and
    every cursor-exposing adapter, ~50 in total, answers its provider's
    400 shape); `query_select`/`paginate` raised on out-of-int64 limits
    and could overflow `start+limit` into a panicking negative slice
    bound with a valid cursor (clamped against the remaining items — a
    huge limit means no effective limit); `crypto.base64_decode`/
    `base64url_decode` raised on malformed input (now total, returning
    `None`); JSON-RPC batch elements that weren't objects, or a
    non-string `method`, crashed eth-jsonrpc/erc4337 (now per-element
    `-32600` Invalid Request per the spec); anaplan built blob names
    from raw path params (now validates identifiers, 400); printify/jira
    parsed unbounded ints from client ids/params (now int64-bounded);
    the router captured an empty param name for a `{}` manifest typo
    (now never matches).

## [0.44.0] — 2026-08-17

### Adapters

- **salesforce-style: JWT bearer grant (RFC 7523)** — the server-to-server
  OAuth flow real connected apps use. `POST /services/oauth2/token` accepts
  `grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer` with an RS256
  `assertion`, verified the way the real endpoint does: base64url segment
  shape, `alg: RS256`, RSA-SHA256 signature against the adapter's fixed
  "connected-app certificate", `iss` (consumer key) and `sub` (or legacy
  `prn`) as actual non-empty strings, `aud` a Salesforce login host, and
  `exp` in the future and within the real ~5-minute window. A valid
  assertion mints a normal session for the `sub` user — with no
  `refresh_token` (JWT clients mint a fresh assertion instead of
  refreshing); failures return the real `invalid_grant` 400. Closes the
  salesforce sweep issue's last item (SOQL v0.22.0, SObject Collections
  v0.37.0).
- **google-iam-style**: the JWT `iss` claim check is now type-strict —
  JSON `null` decodes to Starlark `None` and `None == ""` is `False`, so
  a signed `{"iss":null}` assertion previously passed the emptiness guard.

## [0.43.0] — 2026-08-17

### Adapters

- **New: `emailoctopus-style`** — the 95th adapter, researched from the
  official v2 OpenAPI spec. Bearer API-key auth; lists CRUD with derived
  counts; full contact lifecycle (double-opt-in lists default to `pending`,
  single-opt-in to `subscribed`; unsubscribe/resubscribe; upsert + batch
  with per-row 404s; status filters; 32-hex ids derived from the lowercased
  email); fields + tags CRUD with merge-tag rename cascades; read-only
  campaigns with summary/links/contact reports (v2 has no campaign-create
  API — campaigns are dashboard-authored); automation queue. RFC 7807
  problem+json errors with the provider's exact detail strings and
  `errors[{detail,pointer|parameter}]` on 422; `data` /
  `paging.next.{url,starting_after}` envelope with base64 cursors. v2 has
  no webhook API, so none is simulated.

## [0.42.0] — 2026-08-17

### Adapters

- **instagram-style**: the Graph comment-reader + token-refresh surfaces a
  real client integration needs beyond publish/insights.
  - `GET /v21.0/{media_id}/comments` — authorizes via the `access_token`
    query param (how SDK clients call this endpoint family) or the bearer
    header; two deterministic per-media comments
    (`id/text/username/timestamp/like_count`), Graph `since` filter, 404 on
    unknown media.
  - `GET /v21.0/refresh_access_token` — `grant_type=ig_refresh_token` mints
    a fresh 60-day token for the same user; the old token stays valid until
    its own expiry. Literal route ordered before `/v21.0/{container_id}`.

## [0.41.0] — 2026-08-16

### Engine

- **Bracket-notation form bodies parse into nested dicts/lists** — provider
  SDKs POST urlencoded bodies in the Rails/PHP bracket shape (stripe-node:
  `line_items[0][price_data][currency]=usd&…`), which previously arrived as
  literal flat keys so `body.get("line_items")` was None and every SDK-driven
  create 400'd. `a[b]=v` → nested dicts, `a[]=v` → list appends,
  `a[0][b]=v` → indexed lists with same-index merge; malformed bracketing
  keeps the flat fallback and scalar/structure collisions skip
  order-independently. Found by dogfooding a real stripe-node client.

### Adapters

- **stripe-style**: form-encoded request bodies are valid input, not bad
  JSON — the `_bad_body` guard now accepts `application/x-www-form-urlencoded`
  (the engine parses it into `req.body`); JSON bodies keep the strict
  malformed-JSON 400.

## [0.40.0] — 2026-08-16

### Engine

- **`events_emit_raw` builtin + `Emitter.EmitRaw`** — deliver an exact
  pre-marshaled webhook body instead of the `{type, payload}` envelope.
  Providers whose receivers parse the delivery as the provider's own event
  object (Stripe's `id/object/type/data`, GitHub's event JSON) need the real
  shape on the wire for their SDK parsers; same retry/header/validation
  semantics as `events_emit`, which is unchanged. Found by dogfooding a real
  stripe-node webhook receiver against the stripe-style adapter.
- `stunt llm` reference corrected: the predeclared json module exposes
  `json.decode` / `json.encode`, not `loads` / `dumps`.

### Adapters

- **stripe-style**: webhook deliveries now carry the full Stripe event
  object — the same serialized bytes are HMAC'd and POSTed, so receiver-side
  `webhooks.constructEvent(payload, signature, secret)` both verifies the
  `Stripe-Signature` and parses `event.data.object` like production. Events
  remain recorded in `/v1/events` either way; registration gating unchanged.

## [0.39.0] — 2026-08-16

### Adapters

- **threads-style**: TEXT media containers finish processing immediately.
  Real Threads only requires polling container status for video/image
  uploads — text posts are finished at creation, so real-world clients
  create and publish back-to-back. The simulator was enforcing a 3-second
  processing window on text too, rejecting `threads_publish` with the
  "not finished processing" error. Found by dogfooding a production
  threads client end-to-end against stunt; the
  `simulate_fail` branch and the status-poll endpoint keep the
  derive-on-read machinery.

## [0.38.0] — 2026-08-16

### Adapters

- **stripe-style: full API coverage** — 48 → **158 endpoints**, 15 → 32
  collections. Every core Stripe resource family is now simulated:
  - **Test Clocks** (`/v1/test_clocks` + the real-path
    `/v1/test_helpers/test_clocks` aliases): a KV time offset drives every
    adapter timestamp, so subscription renewals, dispute settlement, payout
    lifecycles, capability activation and session expiry are deterministic
    and assertable without sleeps.
  - **Disputes**: test-card triggered (fraudulent / product_not_received)
    with the `needs_response → under_review → won/lost` derive-on-read
    lifecycle, all 27 evidence fields, submit/close, evidence due-by, funds
    withdrawn and reinstated through the ledger, the full
    `charge.dispute.*` event set.
  - **Balance transactions**: a real ledger over every money movement
    (charge incl. the 2.9%+30¢ processing fee, refund, refund_failure,
    payout, transfer, transfer_reversal, application_fee(+refund), dispute,
    dispute_reversal), account-scoped rows, full filter set.
  - **Billing**: products, prices, subscriptions (clock-driven renewal +
    auto-charge, `past_due` on decline/no-PM, coupon + tax support),
    subscription items, usage records (metered), invoices (draft → open →
    paid/void/uncollectible; finalize/pay/void/send/lines/upcoming),
    invoice items, credit notes (issuing real refunds), coupons, promotion
    codes, tax rates (exclusive + inclusive).
  - **Checkout Sessions**: payment/subscription/setup modes, hosted
    `/c/pay/{id}` completion page with `{CHECKOUT_SESSION_ID}` redirect
    substitution, decline injection via `payment_method`, expire, line
    items. **SetupIntents** with SCA challenge + decline behavior.
  - **Webhook endpoints**: CRUD + registration-gated delivery per
    `enabled_events` (events always recorded in `/v1/events`).
  - **Files + file links**: multipart upload with real purpose enum.
  - **Connect depth**: persons, capabilities (requested → pending → active),
    external bank accounts (last4 only, default resolution), application
    fees (+ partial refunds, both refund routes), login links, transfer
    partial reversals (`trr_*`, list/retrieve), payout full lifecycle
    (pending → in_transit → paid) + cancel with funds return.
  - **Refunds completion**: cancel (pending → canceled with
    `failure_reason` + `refund_failure` ledger row), charge/payment_intent
    list filters, `balance_transaction` linkage, uncaptured-charge refunds
    release the authorization.

### Engine

- Adapter lint: the provider-ID heuristic now requires a digit in the
  suffix, so real API names (`file_links`) are no longer flagged while
  actual ids (`ch_1Mio2eLkdIwHu7ix`) still are; regression tests added.

## [0.37.0] — 2026-08-16

### Adapters

- **Final P3 slices — the 603-gap sweep is complete.**
  - microsoft-graph: Excel table rows persist (add/list/patch/delete);
    mail folder-scoped lists, drafts create/send, isRead/flag updates;
    calendar single-event GET, accept/decline/tentativelyAccept with
    recorded responses, calendarView windows; numeric `$skip`.
  - xero: invoice totals across ALL line items (integer-cent discount
    factoring, SubTotal/TotalTax/Total/TotalDiscount); partial-payment
    ledger (PAID exactly at zero, over-payment and non-AUTHORISED
    rejected with the real validation messages); contacts PUT true upsert
    with active-name uniqueness.
  - salesforce: reusable refresh tokens (real model, 2h access expiry
    enforced), external-ID upsert ({id, success, created}), composite
    `{ref}` substitution, queryLocator queryMore, SObject Collections
    bulk DML with allOrNone.
  - dune: parameterized execution ({{param}} substitution, 400 on
    missing required), results-by-id JSON + CSV, next_uri pagination.

## [0.36.0] — 2026-08-16

### Adapters

- **Real GraphQL execution for 5 adapters** (thegraph, producthunt, shopify,
  github, braintree — previously substring pattern-matchers): provider-real
  SDL schemas + resolvers over the same collections the REST surface uses,
  via the manifest `graphql:` transport. Arguments, variables, aliases,
  fragments, `@skip/@include`, `__typename`, and introspection all work;
  unknown fields/operations return real errors. Highlights: graph-node
  semantics (where-suffix filters, orderBy, BigInt/BigDecimal, joins);
  Relay connections with per-field payload errors (producthunt); Admin
  2024-10 with `gid://` translation, query/sortKey, mutations with
  userErrors and REST-identical signed webhook payloads (shopify); v4
  conventions with base64 global ids, Actor interface, and issue/comment
  mutations (github); search criteria + charge/void/refund mutations
  (braintree).
- **Final P2 slices.** braze (persisted track events/purchases, export/ids,
  alias merging, validated campaign triggers), hubspot (`/search`
  filterGroups with the full operator set, batch breadth, archive + restore),
  apple-music (library CRUD, ratings, catalog/charts), gsearchconsole
  (dimension cross-product analytics with aggregation, real URL inspection,
  sites lifecycle), netsuite (`!transform` chain, +2 record types), chainlink
  (Functions lifecycle, upkeeps, feed rounds), cognito (refresh grant,
  ForgotPassword, GlobalSignOut, NEW_PASSWORD_REQUIRED challenge).
- **Resumable uploads** (S3 multipart uploadId/parts with InvalidPart, Azure
  Put Block/Put Block List, drive + youtube sessions with keyed
  `concurrency_key` chunk serialization and 308/Range semantics).
- **Soft-delete semantics** across stripe (`deleted:true`), qbo
  (`Active=false`), xero (VOIDED), salesforce (`isDeleted` + `queryAll`),
  dropbox/graph (trash cascade + restore).
- Review fixed: producthunt Int-variable coercion + numeric NEWEST ordering,
  shopify webhook payload parity, keyed upload sessions (chunk-retry
  corruption), ms-graph frozen timestamps.
- **`smartbill-style` adapter** — a SmartBill-style Romanian invoicing
  API simulator on the real version-free surface: invoices
  (create/get/cancel/restore/paymentstatus with per-line VAT totals),
  estimates, purchase invoices, payments (`{payment: {...}}` envelope)
  that drive paid/unpaid transitions, warehouse-grouped stocks,
  document/send, tax/series metadata; Basic auth, JSON-numeric money,
  `errorText` errors, documents read by `cif`+`seriesname`+`number`.
  Includes a conformance test. Adapter count is now **94**.

## [0.35.0] — 2026-08-15

### Added

- **`fattureincloud-style` adapter** — a Fatture in Cloud-style bookkeeping API
  v2 simulator: entities (companies), received and issued documents (full CRUD
  + metodata categories), suppliers, clients, products (full CRUD), taxes,
  cashbook, webhooks, archive. Models the v2 conventions client code gets
  wrong against thinner sims: Laravel pagination envelopes (`last_page` must
  be followed), `{data}` wrappers, company-id scoping where a foreign id is an
  indistinguishable 404, genuine 401s for missing bearers, and amounts as
  decimal strings (`"9800.00"`). Conformance test included.
- **`escrow-style` adapter** — an Escrow.com-style transaction API simulator
  (public 2017-09-01 surface): create with parties/items/schedules and a
  caller-controlled or defaulted fee split, per-party agreement via PATCH
  action, secured-state transitions, lookup by id or caller reference, webhook
  registration, and a clearly-namespaced `/sim/transaction/{id}/fund`
  affordance standing in for the hosted payment page no API can drive.
  Conformance test included.

### Adapters

- **Real inbound signature verification + clock adoption.** AWS SigV4 (from
  the documented synthetic credentials), Azure SharedKey and SAS (including
  the `RootManageSharedAccessKey` connection string), inbound HMACs for the
  KYC providers, and cryptographic webhook receivers (xero, cloudkit ECDSA,
  github) now verify on the way in instead of accepting any token. Sixteen
  adapters derive time from the injectable clock rather than wall time, so
  TTL/expiry behavior is deterministic under test.

## [0.34.0] — 2026-08-15

### Adapters

- **Eight P2 slices.** paypal (fixed a 500 on every refund — non-iterable
  string in the cents parser; authorization lifecycle with
  ORDER_NOT_APPROVED / AMOUNT_EXCEEDS_AUTHORIZATION / terminal 422s, refund
  PENDING→COMPLETED with refunded_amount bookkeeping), jira (real field
  storage with per-field 400s, full JQL — IN/NOT IN/`~`/IS EMPTY with
  AND/OR precedence and ORDER BY, workflow-constrained transitions with
  resolution semantics, comment CRUD), github (PR PATCH/merge/reviews,
  issue comments + labels, state validation), shopify (order
  create/cancel/close state machine, financial_status derived from the
  transaction history, line-item fulfillment, customer CRUD, product
  field-merge), psd2 (payment initiation with consentId validation and
  RCVD→ACTC→ACSC/RJCT lifecycle, consent-bound account access, SCA
  intermediate states — plus fixed float-coercion bugs that had made token
  expiry dead code), revenuecat (real RC subscriber schema, entitlement
  expiry math, receipt validation, lifecycle webhooks), plaid (sync
  modify/remove with cursor math, link_token-bound sessions, institutions
  + sandbox endpoints), square (autocomplete semantics, ListPayments/
  ListPaymentRefunds, refund ceilings + currency match, orders/calculate).

## [0.33.0] — 2026-08-15

### Added

- **`json_safe_decode(s)` builtin** — total JSON decode for handlers
  validating untrusted JSON (JWT claims, multipart metadata): returns the
  value or `None` instead of raising. Numbers decode as ints when integral,
  matching the stdlib `json.decode`.

### Adapters

- **Real inbound JWT verification (stunt-nu5).** Six auth adapters now
  verify inbound JWTs cryptographically and serve real JWKS from fixed
  synthetic key material: signin-with-apple (ES256 id_tokens +
  client_secret verification, `/auth/keys` JWKS), apple-apns (ES256
  provider-token signature + expiry, 403 ExpiredProviderToken /
  InvalidProviderToken), aws-cognito (real RS256 tokens with kid and claim
  sets, pool-path JWKS, inbound signature/iss/exp/token_use), entra-id
  (minted tokens carry aud/iat/exp and are signature-verified with kid/iss/
  aud cross-checks), google-style + google-iam (RS256 id_tokens on openid
  scope, `/oauth2/v3/certs` JWKS, JWT-bearer grants cryptographically
  verified). Malformed tokens 4xx cleanly.
- **Eight P2 slices.** stripe: decline/SCA magic test cards (real
  decline_codes, requires_action + 3DS confirmation), refund state machine
  with fleet-wide over-refund guard, `GET /v1/events`. drive: real `q`
  grammar, OAuth2 with validated tokens, live changes feed.
  appstoreconnect: appStoreVersions lifecycle (PREPARE_FOR_SUBMISSION →
  READY_FOR_SALE), app PATCH, bundleId dedupe. anaplan: chunked file
  upload/download, imports that apply uploaded data, exports symmetric.
  azure-servicebus: peek-lock receive with per-delivery rotating LockTokens
  (complete/renew/abandon/defer, 410 lock-lost), topics + subscription
  fan-out. marketo: custom-field upserts with per-record sync status, bulk
  extract with downloadable results, /leads/describe. firebase:
  token-bound getAccountInfo, securetoken refresh, Firestore runQuery,
  documentId + nested paths, FCM topic/condition routing. gdocs: structural
  document model with the real batchUpdate vocabulary (utf16-aware
  insertText, deleteContentRange, paragraph/text styles, bullets, page
  breaks, images; unknown requests 400). jumio verified complete from the
  async slice.

## [0.32.0] — 2026-08-15

### Adapters

- **Seven P1 sev-3 gaps closed** (braintree, apple-searchads, adyen, zuora,
  azure-devops, helius, cloudflare — 32 gaps, 50 endpoints, 56 test cases):
  - **braintree** — full transaction state machine (authorized →
    submitted_for_settlement → settled, derive-on-read) with real error codes
    (void 91506, refund 91507, over-refund 91521, amount 81501), partial
    captures, authorization expiry, advanced_search with the real criteria
    vocabulary, and subscriptions/plans with billing cycles + signed
    subscription webhooks.
  - **apple-searchads** — ES256 client-secret JWT → bearer OAuth2 exchange
    (validated, stored, expiring), campaign PATCH, keyword single/bulk
    update + delete.
  - **adyen** — 3DS `/payments/details` (fingerprint → authorised/refused),
    modification amount ceilings (422s), paymentLinks lifecycle.
  - **zuora** — payments applied to invoices (partial application, unapply
    with balance restoration), subscription-generated invoices, computed
    billing preview, cancellation_policy semantics.
  - **azure-devops** — pipelines + runs (queued → in_progress → completed),
    git pushes that actually store commits/refs, items served from stored
    state, work-item patch-document REST semantics, WIQL subset.
  - **helius** — parsed transactions (TRANSFER/SWAP, filters, cursor
    paging), sendTransaction → getSignatureStatuses linked
    (processed → confirmed → finalized), getTransaction/getBalance.
  - **cloudflare** — DNS record CRUD, a D1 query engine (SELECT subset,
    INSERT/UPDATE, CREATE TABLE, 400 on unknown SQL), store-backed
    firewall/page-rule CRUD, multipart worker deploys.
  Review fixed: zuora config-sink callouts + partial-unapply bookkeeping,
  D1 empty-select `_rid` leak, patch-document validation, crash-path 400s,
  confirmation-timestamp stability, error-code test pins.

## [0.31.0] — 2026-08-14

### Adapters

- **Async state machines across 18 adapters (derive-on-read).** Background
  tasks, checks, messages, and deploys no longer complete instantly or stall
  forever: docs store `_running_at`/`_done_at` at create time, every read
  derives the current state from the (injectable) clock — provider-real
  vocabularies, 1s to in-flight, 3s to terminal — persists the transition,
  and fires the provider's signed webhook exactly once per new state.
  Twilio messages `queued→sent→delivered` (with status-callback webhooks at
  each hop and the real `+15005550001` invalid-number magic trigger);
  SendGrid `processed→delivered/dropped`; Onfido `in_progress→complete`
  (clear/consider) and Jumio/Persona KYC lifecycles; Dune executions
  `PENDING→EXECUTING→COMPLETED/FAILED`; GitHub Actions runs
  `queued→in_progress→completed` with conclusions; ASC builds
  `PROCESSING→VALID/INVALID`; Cloudflare deploys and zones; Anaplan tasks;
  Chainlink Functions; ERC-4337 userOps; eth-jsonrpc receipts; WhatsApp/
  Instagram/Threads delivery states; Resend `queued→sent→delivered/bounced`.
  Failure injection: provider-real sandbox triggers where they exist, else a
  documented `simulate_fail` simulator flag. Poll routes carry
  `concurrency_key` so concurrent reads can't double-emit, and
  `TestTwilioStyleLifecycleEmitsOnce` pins the exactly-once guarantee.

## [0.30.0] — 2026-08-14

### Adapters

- **Real token validation (401 + expiry) across 34 adapters.** Protected
  routes resolve the presented credential against the adapter's token store
  and enforce expiry via the engine clock — the invalid/expired-token 401
  paths that auth-handling code exists to exercise are finally testable.
  Where minting didn't record expiry, tokens now store `expires_at` at the
  provider's real TTL (Google 3599, GitHub installation 3600, LinkedIn 60d,
  Discord 7d, …). Static tokens used by existing tests are seeded insert-once
  (runtime-computed far-future expiry, race-safe get-then-insert), so
  validation enforces without breaking them; OAuth-minted flows keep working
  end-to-end; google and entra-id already validated and gained only the
  expiry half. ~20 adapter tests gained a bogus-token → 401 negative case.
  apple-music registers its developer JWT in a token registry (forged
  ES256-header JWTs now 401); photos/youtube enforce the advertised 3599 TTL;
  instagram/threads 401s carry Meta's `type: OAuthException` + `fbtrace_id`.

## [0.29.0] — 2026-08-14

### Adapters

- **Per-provider signed webhook delivery across 17 adapters.** Every adapter
  now emits its provider's real webhook events at the right state changes,
  registered through the provider's real endpoint, signed with the provider's
  real scheme where one exists: resend (Svix `svix-*` headers), sendgrid
  (ECDSA P-256 over ts+body, public key documented), slack
  (`X-Slack-Signature` `v0=` + `url_verification` handshake), github
  (`X-Hub-Signature-256` with the **per-hook** secret, no longer a global
  constant), braintree (`bt_signature`/`bt_payload` + `bt-hash` HMAC-SHA1,
  signed `check` on registration), adyen (`additionalData.hmacSignature`
  base64 HMAC-SHA256 over the escaped-field signing string), zuora, printify
  (`X-Potify-Signature`), printful (`X-Pful-Signature`), zendesk (base64
  HMAC over ts+body). microsoft-graph implements the validationToken +
  clientState subscription model. Adapters whose providers sign nothing
  (braze, revenuecat, paypal, jira, azure-devops, helius) emit real-shaped
  envelopes unsigned-by-design with the rationale documented — nothing
  invented. Deliveries gate on per-hook event/topic subscription, and secret
  selection matches the hook the emitter is actually targeting (re-registration
  never signs with a stale key).

## [0.28.0] — 2026-08-14

### Adapters

- **Real list-filter/query params across 37 adapters.** The sweep's largest
  gap class — filter params accepted but silently ignored, returning the
  unfiltered superset — is closed: ~210 documented provider params (status
  and date windows, `q`/`$filter`/`sysparm_query`/selector bodies, `fields`
  projections, cursors) now filter, sort, and project via the `query_select`
  builtin before paging, envelope unchanged. Highlights: gmail
  (`q`/`labelIds`/`includeSpamTrash` default-false), gcalendar (overlap-window
  `timeMin`/`timeMax` on end/start respectively, `showDeleted`, `orderBy`
  with the real `singleEvents` 400), ga4 (body-driven
  `dimensionFilter`/`metricFilter` trees, `orderBys`, validation 400s),
  netsuite (the documented operator vocabulary incl. `ANY_OF`/`BETWEEN`/date
  ops and OR groups), servicenow (case-insensitive `sysparm_query` with
  anchored operator parsing and 400 on invalid queries), stripe (10 params
  plus newest-first default ordering and `parameter_invalid_integer` 400s),
  apple-searchads (OR-semantics multi-value selectors, reports conditions),
  psd2 (required `bookingStatus`/`dateFrom` 400s per Berlin Group), zuora
  (case-insensitive `filter[]`), powerplatform (`$filter`/`$orderby` with
  pre-`$skip` `@odata.count`), google-admin (14 params), github (13 params),
  thegraph (`where:` suffix operators incl. corrected `_in`/`_not_in`), and
  22 more. Stripe payouts are now scoped to the `Stripe-Account` header with
  the internal key stripped from responses and webhooks. hn-style unchanged
  (the real API takes no query params).

## [0.27.0] — 2026-08-14

### Added

- **`query_select(items, filter?, order_by?, order_dir?, limit?, offset?, fields?)` builtin** —
  the semantic core behind every provider's list-filter params: filter
  (list of `[field, op, value]` triples, AND'ed; ops `= != > >= < <= contains
  startswith endswith in like`, dotted field paths) → stable sort →
  offset/limit slice → field projection, in one call. Numbers compare
  numerically, ISO-8601 strings chronologically. Each adapter translates its
  provider's query syntax (`$filter`, SOQL `WHERE`, `q=`, `sysparm_query`, …)
  into triples — closing the sweep's largest gap class (filter params silently
  ignored, ~40 adapters). First wired in `shopify-style` (orders:
  status/financial_status/fulfillment_status/since_id/ids/created_at_min/max,
  `fields` projection) and `twilio-style` (messages: `To`/`From`/`DateSent`
  windows excluding queued messages).

## [0.26.0] — 2026-08-14

### Added

- **`parse_multipart(content_type, body)` builtin** — decodes
  `multipart/form-data` requests inside handlers, returning
  `(parts, err)` with each part as `{name, filename, content_type, data}`
  (raw bytes; binary parts round-trip through `store_blob` exactly). Unblocks
  document/file-upload endpoints (Onfido/Jumio document scans, WhatsApp media,
  Cloudflare Worker deploys, Drive multipart uploads, Pinata pinning) that
  previously had to fall back to JSON shims. First wired in `whatsapp-style`,
  whose media upload now accepts the real Cloud API shape and whose media
  metadata reports the upload's real `sha256`/`file_size` with a local
  content-download endpoint (`GET /v21.0/{media_id}/content`) for byte-exact
  retrieval.
- **`crypto.ec_public_jwk(pub_pem)`** — the EC P-256 public key's JWK params
  `{kty, crv, x, y}` (base64url, fixed 32-byte coords), the ES256 counterpart
  to `rsa_public_jwk` for serving JWKS the way Sign in with Apple, APNs, and
  Apple Search Ads do.
- **`crypto.base64url_decode(s)`** — decodes (unpadded) base64url, tolerating
  padding; the inverse of `base64url_encode` for reading JWT segments.


## [0.25.0] — 2026-08-14

### Documentation

- **`stunt llm` builtin summary refreshed** — now lists `paginate`,
  `events_target`, the asymmetric crypto set (`ecdsa_sign_p256`,
  `rsa_sign`, `ed25519_sign`, `rsa_public_jwk`, `base64url_encode`), `raw_body`,
  and OData embedded-param routing (previously HMAC-only). Agent harnesses
  capturing `stunt llm` get the current handler API.
- README winget install path bumped to the current release.

## [0.24.0] — 2026-08-14

### Adapters

- **discord-style: WebSocket Gateway + Ed25519-signed interactions.** The
  dominant bot pattern — event-driven over the Gateway plus signed interactions
  — was entirely absent:
  - **WebSocket Gateway** (`ws /gateway`): sends HELLO, awaits IDENTIFY, sends
    READY, then dispatches a synthetic `MESSAGE_CREATE`.
  - **Ed25519-signed outbound**: `MESSAGE_CREATE` deliveries signed with Ed25519
    over timestamp+body (`X-Signature-Ed25519` + `X-Signature-Timestamp`).
  - **Inbound `POST /interactions`**: verifies the Ed25519 signature
    (ts+raw_body); valid → 200 (PONG/deferred), invalid → 401.

## [0.23.0] — 2026-08-14

### Starlark handler API

- **`crypto.ed25519_sign` / `crypto.ed25519_verify`** — Ed25519 signature over
  the raw message (the last asymmetric scheme the crypto module lacked),
  unblocking Discord's signed interactions and the deferred
  discord/plaid/sendgrid signing work. PEM keys in, encoded signature out
  (hex/base64/base64url); verify returns `False` on a bad signature.

## [0.22.0] — 2026-08-14

### Adapters

- **salesforce-style: general SOQL query engine.** Beyond `WHERE Id = '...'`, the
  query endpoint now evaluates a general WHERE clause — comparators
  (`=, !=, <, <=, >, >=`), `IN ('a','b')`, `LIKE 'pattern'` (`%` wildcards),
  and `AND`/`OR` with correct precedence — plus `ORDER BY field [ASC|DESC]` and
  `LIMIT`/`OFFSET` paging. Non-trivial read paths are now testable.
  (SObject Collections bulk DML + JWT bearer grant remain.)

## [0.21.0] — 2026-08-14

### Adapters

- **CRUD teardown (DELETE) across REST adapters.** ~18 adapters that implemented
  Create+Read but not Delete now support `DELETE` for their store-backed
  resources (reusing each adapter's auth + not-found helpers, real-provider
  status codes), so create→delete lifecycle test flows can clean up:
  aws-s3 (buckets), cloudflare (zones/workers/r2/d1), firebase (Firestore
  documents), gmail (messages/drafts/labels), google-admin (groups), jira
  (issues), microsoft-graph (messages/events/driveItems/teams channels),
  photos (albums), qbo (customers/invoices), shopify, square, xero, youtube,
  zendesk, netsuite, apps-script. (gcalendar already had full CRUD.)

## [0.20.0] — 2026-08-14

### Engine

- **OData key-in-parens routing.** `matchRoute` now supports an embedded single
  `{param}` within a literal segment (`prefix{param}suffix`, e.g.
  `/accounts({accountid})`), capturing the middle — so OData single-entity URLs
  that previously 404'd now route. Whole-segment `{name}` and literal segments
  are unchanged.

### Adapters

- **powerplatform-style Dataverse write side.** `POST`/`PATCH`/`DELETE
  /accounts` and `GET /accounts({accountid})`, backed by a collection seeded
  from the fixture; list honors `$select` (projection) and `$count`
  (`@odata.count`), with `@odata.nextLink` paging.

## [0.19.0] — 2026-08-14

### Adapters

- **Byte-exact binary round-trip (aws-s3, azure-storage).** Object content
  moved out of the JSON-backed collection (which stored a stringified body map
  for JSON, `""` for binary, and corrupted invalid-UTF-8 bytes via
  `json.Marshal`) into the byte-exact filesystem-backed blob store via
  `req.raw_body`, keyed by a path-safe per-object id. The collection holds
  metadata only; size/Content-Length come from the real bytes. Binary
  upload-then-GET now round-trips exactly. (`req.raw_body` documented in
  `adapters/README.md`.)

## [0.18.0] — 2026-08-14

### Adapters

- **OAuth2 refresh_token grant.** x-articles-style, threads-style,
  salesforce-style, and bluesky-style now issue a refresh_token they honor
  (and rotate on use), so the 401→refresh→retry loop is testable. (google,
  linkedin, qbo, reddit, aws-cognito already supported refresh.)
  - x-articles: `refresh_token` grant added (was `unsupported_grant_type`).
  - threads: auth-code now returns a `refresh_token`; refresh grant added.
  - salesforce: `_issue_token` mints + returns a `refresh_token`; the refresh
    branch now validates it.
  - bluesky: new `POST /xrpc/com.atproto.server.refreshSession` — the minted
    `refreshJwt` is now usable.

## [0.17.0] — 2026-08-14

### Adapters

- **tenderly-style: revert/failure path + execution artifacts.** The simulator's
  core "will this tx revert, and why?" was unreachable (every result hardcoded
  `status=true`, empty trace). Now reachable two ways — an explicit
  `{"revert": true, "revert_reason"}` body flag, or calldata beginning with the
  `Error(string)` selector `0x08c379a0` — producing `status: false`, a
  `revert_reason`, and an ABI-encoded revert output. Value transfers synthesize
  a Transfer event log + balance overrides. Stored simulations are retrievable
  via `GET .../simulations/{id}` and listable via `GET .../simulations`.

## [0.16.0] — 2026-08-14

### Adapters

- **Idempotency across the payment/ERP adapters.** Completes the idempotency
  gap (`stunt-9of`; stripe shipped in v0.15.0, square already had its own):
  - **adyen-style / braintree-style** — honor the `Idempotency-Key` header on
    creates (replay the original response, scoped by method+path+collection+key;
    2xx only), so retry/idempotency logic is testable.
  - **netsuite-style** — NetSuite's model is `externalId` upsert: a second create
    with the same `externalId` returns the existing record's `Location` instead
    of duplicating.

## [0.15.0] — 2026-08-14

### Adapters

- **stripe-style: Idempotency-Key on payment writes.** A write carrying the
  `Idempotency-Key` header now replays the original response verbatim (scoped by
  method+path+collection+key so a reused key never collides across endpoints;
  only 2xx responses are cached). Retrofitted on payment_intents
  create/confirm/capture, charges create, and refunds create — so retry/
  idempotency logic is testable against the flagship adapter. (square-style
  already had its own; adyen/braintree/netsuite follow the same pattern.)

## [0.14.0] — 2026-08-14

### Adapters

- **stripe-style: PaymentIntents, PaymentMethods, first-class Refunds.** Adds
  Stripe's canonical modern payment objects (Charges-for-direct-use is
  deprecated) so the common integration path is testable:
  - **PaymentIntents** — create/retrieve/list + confirm + capture with the real
    state machine (`requires_payment_method` → `succeeded` [automatic] /
    `requires_capture` → capture → `succeeded`); `confirm: true` at create.
  - **PaymentMethods** — create/retrieve/attach/detach/list (synthetic card).
  - **Refunds** — first-class `/v1/refunds`: full or partial over a
    `payment_intent` or `charge`, `reason`; decrements `amount_received`.
  - Signed webhook events on transitions (`payment_intent.*`, `refund.created`,
    `charge.refunded`); paginated lists with `?customer=` / `?payment_intent=`.

## [0.13.0] — 2026-08-14

### Adapters

- **entra-id-style issues real RS256 JWTs.** The access token is now signed
  with RS256 (`rsa_sign` over the real base64url `header.payload`) instead of
  the literal `"mock-signature-..."`, and the adapter serves
  `/common/discovery/v2.0/keys` JWKS so a server-side token-verification flow
  runs end-to-end. The minted token verifies against the served JWKS in a new
  engine test. Same recipe applies to the remaining JWT adapters.

### Starlark handler API

- **`crypto.rsa_public_jwk(public_key_pem)`** — returns the RSA public key's
  JWK params `{kty, n, e}` (base64url) for serving JWKS endpoints.
- **`crypto.base64url_encode(data)`** — real URL-safe base64 (no padding) for
  JWT header/payload segments.

## [0.12.0] — 2026-08-13

### Starlark handler API

- **Asymmetric signature primitives.** The `crypto` module gains ECDSA P-256
  and RSA sign/verify — the algorithms JWT issuers and signed webhooks use that
  a symmetric MAC cannot satisfy:
  - `ecdsa_sign_p256` / `ecdsa_verify_p256` — ES256, raw r‖s (64 bytes).
  - `rsa_sign` / `rsa_verify` — RS256, PKCS#1 v1.5 + SHA-256 (deterministic).
  - `encoding` now accepts `base64url` (JWT segments); new `decodeDigest` for
    verify.
  - Keys arrive as PEM strings the adapter supplies (ship a fixed keypair for
    determinism); charter expanded to MAC + hash + asymmetric signature (still
    no encryption/KDF/RNG/key-gen). `verify` returns `False` on a bad
    signature, errors only on an unparseable/wrong-type key.
  - Unblocks (per-adapter follow-ups): RS256 JWTs + JWKS for signin-with-apple,
    entra-id, aws-cognito, firebase, google-style, appstoreconnect; ES256 for
    sendgrid; the asymmetric webhook signers deferred in v0.8.0/v0.11.0.

## [0.11.0] — 2026-08-13

### Adapters

- **More signed webhook deliveries.** Extended the v0.8.0 signing sweep to
  three providers whose real webhooks HMAC every delivery, each verified
  against the real formula in a new engine test:
  - **whatsapp-style (Meta)** — `X-Hub-Signature-256: sha256=<hex>`; secret
    `whatsapp_stunt_mock_app_secret_2026`.
  - **square-style** — `X-Square-HmacSha256-Signature: base64(...)` over the
    notification URL + body; key `sq0sip_stunt_mock_signature_key_2026`.
  - **twilio-style** — `X-Twilio-Signature: base64(HMAC-SHA1(AUTH_TOKEN,
    url+body))`; closes the v0.8.0 "twilio deferred" item.

### Starlark handler API

- **`events_target()` builtin** — returns the service's currently-registered
  webhook URL (or `None`). Needed by providers (Twilio, Square) whose
  signature MACs the destination URL; backed by a new `Emitter.Target`
  accessor.

## [0.10.0] — 2026-08-13

### Adapters

- **List pagination across the REST corpus.** Retrofitted cursor paging onto
  every REST list endpoint using the `paginate` builtin, each surfacing the
  next cursor in its provider's own envelope: Google family
  (`pageSize`/`pageToken` → `nextPageToken`), Slack (`response_metadata.next_cursor`),
  Square (top-level `cursor`), Shopify REST (`Link: rel="next"` header),
  OData/Microsoft/Azure (`@odata.nextLink`), HubSpot-style (`after`), and
  Zendesk/Jira/Twitter/Xero/Google-Workspace/drive/dropbox plus the rest.
  `limit` missing/`<=0` disables paging, so unmodified callers keep prior
  behavior. GraphQL connection fields, gRPC unary lists, and non-list
  endpoints were intentionally skipped.

### Tests

- **`TestQCAllAdapterScriptsParse`** — a permanent guard that parses every
  reference adapter's Starlark upfront. `TestQCBootAllReferenceAdapters`
  validates manifests but parses handler scripts lazily at request time, so a
  Starlark syntax error (e.g. a Python-ism like `try/except`) previously
  survived boot and surfaced only as a 500. The new guard catches such errors
  in the test suite instead.

## [0.9.0] — 2026-08-13

### Starlark handler API

- **List pagination builtin.** New pure `paginate(items, limit?, cursor?)`
  builtin, available in every handler VM, returns `(page, next_cursor)`.
  `limit` of `None`/`<=0` disables paging (so unmodified handlers are
  unchanged); `cursor` is an opaque offset token. The adapter owns the
  provider envelope (`has_more` / `nextPageToken` / `@odata.nextLink`) and
  maps its cursor query param to the token — see the new Pagination section
  in `adapters/README.md`. First slice of closing the cross-adapter
  pagination gap.

### Adapters

- **stripe-style** list endpoints (charges, customers, accounts, transfers,
  payouts) now honor `limit` (1–100, default 10) and `starting_after`
  (cursor by object id) and report `has_more`. An unknown `starting_after`
  id returns a Stripe-shaped 400 instead of silently paging from the start.

## [0.8.0] — 2026-08-13

### Adapters

- **Computed webhook signatures.** The stripe-style, github-style, and
  shopify-style adapters now **compute and attach** their provider's real
  webhook signature on every delivery (previously documented only), so a
  receiver's signature-verification code path runs against stunt. Each adapter
  signs the exact `events_body` bytes with a fixed, documented mock secret
  (configure your receiver with it):
  - **stripe-style** — `Stripe-Signature: t=<unix>,v1=<hex>` over
    `"{t}.{body}"`; secret `whsec_stunt_mock_…`.
  - **github-style** — `X-Hub-Signature-256: sha256=<hex>` + `X-GitHub-Event`;
    SHA-256 only (legacy SHA-1 omitted); secret `stunt_mock_github_…`. Routing
    `workflow_dispatch` through the subscription gate also fixes a pre-existing
    inconsistency (it emitted even with no hook registered).
  - **shopify-style** — `X-Shopify-Hmac-SHA256` (**base64**); secret
    `shpss_stunt_mock_…`.
  - Each delivery is verified against the real provider formula in a new
    engine-integration test. Stunt POSTs its `{type, payload}` envelope, so the
    raw-body MAC verifies but this exercises the signature-verification path,
    not the provider's event-schema parser.
  - Deferred (need schemes the current primitives don't cover): adyen-style
    (in-body derived-field signature), braintree-style (SHA-1 + raw-byte keys +
    form delivery), twilio-style (SHA-1 over URL + body hash).

## [0.7.0] — 2026-08-13

### Starlark handler API

- **Deterministic identity-token timing.** `identity.Issuer` now mints and
  validates against the engine's injectable clock (`NewIssuerWithClock`),
  instead of `time.Now()`. Token expiry no longer leaks wall-clock time, so
  auth flows are deterministic for record/replay. `NewIssuer` (real clock) is
  unchanged, so existing callers behave identically.

## [0.6.0] — 2026-08-13

### Starlark handler API

- **`blob.append` + `blob.Store.Append`.** The blob store gains an append path
  (`O_APPEND`, returns the new total size, preserves `content_type` from
  creation) so resumable uploads append each chunk in place — O(chunk)
  regardless of how large the partial has grown — instead of reading,
  concatenating, and re-writing the whole blob per chunk (the O(k·N²)
  read-concat-rewrite). A failed append rolls back to its pre-append size, so a
  caller retry re-appends exactly once. Append is not linearizable across
  concurrent appends to the same id; the caller must serialize (the Graph
  upload endpoint already does, via `concurrency_key`).
- **`clock.unix_to_rfc3339(unix_seconds)`.** Renders a Unix timestamp as
  RFC3339. Accepts int or float — timestamps stored in a collection round-trip
  through JSON as floats, so a strict int unpack rejected them.
- **`engine.WithClock` option.** `New` accepts an optional clock so time-based
  adapter behavior is testable against a virtual clock (production defaults to
  real time).

### Adapters

- **microsoft-graph-style: real resumable-upload lifecycle.** Upload sessions
  now expire at a real ~48h TTL (was a `2030-…` placeholder) and abandoned
  sessions plus their partial blobs are reclaimed — sweep-on-create and
  expire-on-access, both pure Starlark on the injectable clock. The chunk
  handler uses `blob.append`; the final range reads the assembled bytes once.
  HTTP contract of `/v1.0/_upload/{session}` (202/201/404/416/409) is
  unchanged. Closes #17.

## [0.5.1] — 2026-08-12

### Engine

- **Capped response-body capture.** The request-log recorder no longer buffers
  the entire response body in memory for the request lifetime — it tees the
  response stream the way the request side does, retaining at most a 64 KB
  sample while writing every byte through to the client. Fixes the multi-MB
  media-response duplication (#5 part 1). Abandoned resumable-upload sessions
  and quadratic blob rewrites (#5 part 2) remain a low-priority follow-up.

## [0.5.0] — 2026-08-12

### Starlark handler API

- **Webhook-delivery signing.** Adapters can now compute (not just set) a
  webhook signature, so a real receiver's signature-verification code path can
  be exercised against stunt (Stripe, GitHub, Shopify, Slack, Twilio, Adyen).
  Three additions:
  - **`crypto` module** — `hmac_sha256`, `hmac_sha1`, `sha256` (with an
    `encoding="hex"|"base64"` kwarg), plus `base64_encode`/`base64_decode`.
    Stateless, registered next to `json`. Scope: MAC + hash only.
  - **`events_body(event_type, payload?)`** — returns the **exact** on-wire
    JSON body `events_emit` will POST, via a single shared `events.MarshalEnvelope`
    so a signature computed over it verifies against the bytes the sink receives
    (the load-bearing invariant, pinned by a byte-equality test).
  - **`clock` module** — `now_unix()` / `now_rfc3339()`, backed by the engine's
    injectable `clock.Clock` (real today; the virtual mode is the seam for
    future record/replay) — no new determinism leak.
  - Tests: crypto KAT (RFC/HMAC vectors incl. a corrected SHA256("") vector),
    `clock` determinism, the `events_body`↔`Emit` byte-equality pin, and
    end-to-end Stripe-style + GitHub-style deliveries verified with the real
    SDK formulas on an httptest sink.
  - Out of scope (follow-up): converting the in-repo adapters' documented-but-
    uncomputed schemes into working code, and retrofitting `identity` onto the
    injectable clock.

## [0.4.2] — 2026-08-12

> v0.4.1 was tagged but the release Action failed at the `just ci` gofmt gate
> (an unformatted `engine.go`); it never published. v0.4.2 is the first
> published 0.4.x — same #4 change, plus the formatting fix.

### Adapters

- **Per-endpoint request serialization (`concurrency_key`).** An endpoint can
  declare `concurrency_key: <param>` in `adapter.yaml`; concurrent calls sharing
  that path-param value (e.g. a Graph upload session id) then run under a
  per-key lock, so a handler's read-modify-write across stores is atomic per
  key. Closes the microsoft-graph-style resumable-upload TOCTOU (#4): two
  concurrent chunks on the same session now yield one `202` and one `416`
  instead of a corrupted/duplicated write. Opt-in; handlers are unchanged, and
  calls with different keys still run in parallel.

## [0.4.0] — 2026-08-12

### Webhooks

- **Custom headers on `events_emit`.** `events_emit(event_type, payload?, headers?)`
  now accepts an optional `headers` dict, applied to the outgoing webhook POST
  on top of the default `Content-Type: application/json` (a caller `Content-Type`
  overrides it). Adapters can now set `Stripe-Signature`, `X-Hub-Signature-256`,
  `X-GitHub-Event`, and any other delivery header — closing the asymmetry with
  `respond`, which already accepted headers. Reserved headers (`Host`,
  `Content-Length`) and any CR/LF are rejected to prevent header/request
  smuggling. (Computing a signature in Starlark — HMAC/clock/stable-body
  primitives — is tracked separately as the webhook-signing follow-up.)

## [0.3.0] — 2026-08-12

### Server lifecycle (`stunt stop` / `stunt down`)

- **Cross-platform server shutdown.** `stunt stop`/`down` now work on Windows.
  Previously they failed — Go's `os.Process.Signal` only honors `os.Kill` on
  Windows, so the Unix signal path errored (`pid not running`) and left the
  server holding its port. Process control is now build-tag-split
  (`proc_unix.go` / `proc_windows.go`); the Windows liveness probe uses
  `OpenProcess` + `GetExitCodeProcess`, and registry pruning of dead entries
  now works on Windows too.
- **Graceful shutdown via the dashboard.** A new authenticated `POST /api/shutdown`
  endpoint cancels the server's shutdown context (the same path Ctrl-C/SIGTERM
  takes), so `stunt stop`/`down` — and the dashboard's instance-stop button —
  shut the server down **gracefully** (draining in-flight requests, freeing the
  port cleanly) on every platform, falling back to a platform signal then a hard
  kill only if the dashboard is unreachable. Windows stops are no longer
  hard-kills.

### Starlark handler API

- **`req` supports attribute access.** `req.method`, `req.headers`, `req.body`,
  … now work alongside the existing dict style (`req["method"]`, `req.get("query")`).
  Previously `req` was a plain dict, so `req.headers` failed at runtime. Both
  styles work; no adapter changes required.
- **Case-insensitive request headers.** `req.headers` lookups are now
  case-insensitive — `req.headers.get("authorization")`, `.get("Authorization")`,
  and `req.headers["AUTHORIZATION"]` all resolve to the same value — and rule
  `match.headers` matching is case-insensitive too. The per-adapter lowercase
  workarounds in `lib.star` are now harmless redundancy.

### Engine

- **Configurable request body limit with honest overflow.** Services can set
  `max_body_bytes` in `stunt.yaml` (default stays 1 MiB). Oversize bodies now
  return **413** instead of being silently truncated; the request-log recorder
  tees the body stream (capture stays capped at 64 KB) so handlers always see
  the full, untruncated bytes.
- **`req["host"]` in Starlark handlers.** The request Host header is injected
  into the request dict, so adapters can mint self-referential URLs (media
  `baseUrl`, upload session `uploadUrl`) that point back at the simulator.

### Adapters

- **photos-style:** real media plane. Uploaded bytes are stored and linked to
  created media items; `baseUrl` is computed at read time from the request
  host; new `GET /v1/media-dl/{id}` with strict `=d`/`=dv` semantics (bare
  baseUrl serves a distinct derivative payload); new `GET /v1/mediaItems/{id}`;
  list/search honor `pageSize`/`pageToken` and emit `nextPageToken`.
- **microsoft-graph-style:** strict OneDrive write plane. Simple upload
  (`PUT root:/{name}:/content` + folder variant) with real conflictBehavior
  semantics, createFolder, per-parent child listing, path resolution with
  `?select=id`, `GET items/{id}/content`, and the full resumable upload
  protocol (`createUploadSession`, self-referential `uploadUrl`, sequential
  Content-Range chunks with 416 on violations, 202 + `nextExpectedRanges`,
  201 + driveItem on the final range, session invalidation).

## [0.2.2] — 2026-07-24

### Housekeeping

- **History scrub:** removed an internal QA/dogfood report
  (`DOGFOOD_REPORT_PLAN1.md`) that had been accidentally committed. It contained
  no secrets (only a synthetic test token, `sk_df_SECRET_xyz`) — purely internal
  process notes. The file is gone from the repo, all history, and `.gitignore`
  now blocks `DOGFOOD_REPORT*.md` / `*-findings.md`. Released as a new version
  only because the Go module proxy is immutable (v0.2.1's cached zip still
  carries the file); v0.2.2 is the first clean version.

## [0.2.1] — 2026-07-24

> v0.2.0 was tagged but never published (a Windows cross-compile bug — Unix-only
> `unix.Flock` compiled under `GOOS=windows` — slipped past the host-only CI gate;
> and the poisoned version is immutable in the Go module proxy). This is the first
> published 0.2.x: same features, with the cross-platform build fix.

### Cross-platform build fix

- Build-tagged the Unix-only `unix.Flock` (registry file lock) and the test's
  `syscall.Kill` (self-SIGTERM) so the **Windows** cross-compile succeeds — they now
  live in `registry_unix.go` / `registry_windows.go` (Windows = no-op; atomic temp-rename
  + PID-pruning heals any race) and `sigterm_{unix,windows}_test.go`. All six
  GoReleaser targets (linux/darwin/windows × amd64/arm64) now build; cross-platform
  `go vet` is clean.

### The observability dashboard

Every running stunt server now serves its **own localhost dashboard** — a real-time
request inspector, a state browser, snapshot/restore for deterministic runs, and a
multi-instance manager. No daemon, no IPC: it reads in-process state directly. Every
feature has a matching CLI command with `--json` output for LLMs & CI. Loopback-only,
token-authed, DNS-rebinding-guarded; sensitive headers redacted; logging is async.

#### Request inspector
- **Live feed** of every request hitting your sims — REST, gRPC (unary + streaming),
  and WebSocket — with method, path, status, transport, and **sub-microsecond** timing.
- **Gap-free** WebSocket push (sequence-numbered; reconnect backfills any gap).
- **Search & filter** the feed by service, method, status, or free-text on the path.
- Row detail: full **headers** (redacted) + **bodies**, **copy-as-curl**, **replay**
  (re-issues a request in-process against current state).
- CLI: `stunt ui`, `stunt requests [--json] [--limit N] [--follow]`,
  `stunt request <id>`, `stunt replay <id>`.

#### State browser
- Browse, read-only, what your tests created: **collections** (SQLite docs, with
  counts), **kv** (namespaced pairs), and **blobs** (uploaded files). Closes the
  "did my POST create the right state?" loop that a wire-only inspector can't.
- CLI: `stunt state collections|collection|kv|blobs <svc> [--json]`.

#### Snapshot, restore & reset — deterministic runs
- **`stunt reset [<svc>] [--all]`** — wipe state to a clean slate.
- **`stunt snapshot save|load`** — capture a known-good state to a portable `.tar.gz`
  (a logical dump, not a raw DB copy) and restore the exact pre-test state, enabling
  reproducible test runs.
- Dashboard ⤓/⤒ controls mirror the CLI.

#### Instance manager
- **Global registry** (`~/.stunt/instances.json`) tracks every running server across
  all manifests; **`stunt ps`** lists them, **`stunt stop [<pid>]`** stops them.
- **Self-healing**: dead entries prune on the next read via a PID-liveness check.
- Dashboard **instances** tab lists siblings, jumps to another instance's dashboard,
  and stops any of them.

#### Reliability & internals
- Async SQLite request log (off the request hot path); bounded ring (last 1000/server);
  `busy_timeout` + writer drain fixes a `SQLITE_BUSY` race on reopen.
- `--json` on every dashboard command; documented in `stunt llm` (regrouped under a
  dedicated section) + the new exhaustive `docs/dashboard.md` guide.

### Documentation
- New `docs/dashboard.md` (9-section exhaustive reference) + 6 curated screenshots.
- README gains an "Observability dashboard" section + status bump.

---

## [0.1.0] — initial public release

The foundation: 91-adapter catalog (100% versioned, all SYNTHETIC-data-only, enforced
by `stunt adapter lint`), sandboxed Starlark adapters, SQLite state, REST/gRPC/WebSocket/
GraphQL transports, optional local-TLS subdomain proxy, OpenAPI/HAR/proto import,
`stunt plan`/`stunt doctor`/`stunt catalog`, and the LLM operability layer
(`AGENTS.md` + `stunt llm` + `--json`). Homebrew cask + winget distribution.
