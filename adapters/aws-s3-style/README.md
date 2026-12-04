# Amazon S3-style adapter

A stunt adapter for simulating **Amazon S3 (API version 2006-03-01)** locally.
All data is synthetic — no real API data is included.

> **Unofficial / not affiliated.** This adapter is not affiliated with, endorsed
> by, or sponsored by Amazon Web Services. "Amazon Web Services", "Amazon S3",
> and related marks are trademarks of their respective owners. See
> [DISCLAIMER](DISCLAIMER) for full terms. This adapter is for **local
> development and testing only**.

## What it simulates

A faithful behavioral mock of Amazon S3's path-style API, designed for local
integration testing without a real AWS account:

- **Create bucket:** `PUT /{bucket}` → `200` (409 `BucketAlreadyOwnedByYou` if it exists).
  `Location` is percent-encoded, so a name holding non-ASCII or control bytes
  still yields a parseable header. Real S3 rejects such names; this simulator
  accepts them.
- **Delete bucket:** `DELETE /{bucket}` → `204`. Per S3 semantics the bucket
  must be empty (otherwise 409 `BucketNotEmpty`); an in-progress multipart
  upload also blocks the delete, so abort or complete it first. Deleting a
  non-existent bucket is an idempotent no-op `204` to keep teardown/cleanup
  flows robust. This is **stricter than AWS documents for general-purpose
  buckets**: AWS states the rule for directory buckets, where it is enforced,
  while for general-purpose buckets it says only that all objects must be
  deleted and recommends clearing incomplete uploads to reclaim storage. It
  does not document `DeleteBucket` with an upload in progress, so refusing the
  delete is an inference there. Because
  `ListMultipartUploads` is not implemented, a client that has lost an upload
  id cannot discover which upload is blocking the delete — `stunt reset
  aws-s3-style` clears the service state.
- **Head bucket:** `HEAD /{bucket}` verifies SigV4 and bucket existence.
- **Copy object:** `PUT /{bucket}/{key}` with `x-amz-copy-source` copies bytes, content type and user metadata; `x-amz-metadata-directive: REPLACE` replaces metadata.
- **Batch delete:** `POST /{bucket}?delete` deletes up to 1000 keys from the SDK XML envelope; missing keys succeed and `Quiet` suppresses successful entries.
- **Upload object:** `PUT /{bucket}/{key}` (body = object content) → `200` with `ETag`.
- **Download object:** `GET /{bucket}/{key}` → `200` with raw body.
- **Object metadata:** `HEAD /{bucket}/{key}` → `200` with `Content-Length`, `ETag`, `Last-Modified`.
- **Delete object:** `DELETE /{bucket}/{key}` → `204` (idempotent).
- **List objects:** `GET /{bucket}?list-type=2&max-keys=N&prefix=...` → **XML**
  `<ListBucketResult>`.
- **Multipart upload:** `POST /{bucket}/{key}?uploads` → `UploadId`; parts
  via `PUT ...?partNumber=N&uploadId=...` (out-of-order accepted, per-part
  `ETag`); `POST ?uploadId=...` completes (assembles the parts into the
  object), `DELETE ?uploadId=...` aborts, `GET ?uploadId=...` lists parts —
  see [Multipart upload](#multipart-upload).
- **Unimplemented subresources** — a `?subresource` the simulator does not
  implement returns `501 NotImplemented` rather than falling through to the
  object operation on the same route. On the bucket that means `?versioning`,
  `?tagging`, `?policy`, `?cors`, `?acl`, `?versions`, `?uploads`, and the
  rest; on an object `?acl`, `?tagging`, `?retention`, `?legal-hold`,
  `?torrent`, and the rest. The guards are asymmetric on purpose: the mutating
  routes — bucket `PUT`/`DELETE` and object `PUT`/`POST`/`DELETE` —
  **allowlist** the parameters a real client may send and reject everything
  else, because a denylist there would let one token added to S3 later silently
  re-open overwriting or destroying state. `x-id` is allowlisted by value too,
  since every AWS SDK sends `x-id=<OperationName>` on every call. The read
  routes use a denylist, since
  falling through on a read is harmless. Presigned-auth parameters
  (`X-Amz-Algorithm`, `X-Amz-Signature`, …) are exempt from the mutating
  guards, since they authenticate the request rather than select a
  subresource. All subresource matching is case-insensitive, so `?Versioning`
  is caught too.
- **Bucket location:** `GET /{bucket}?location` → **XML** `<LocationConstraint>`.
- **ListMultipartUploads:** `GET /{bucket}?uploads` → `501 NotImplemented`.

Objects are **stateful**: an object uploaded via PUT appears in ListObjectsV2 for
the same bucket, enabling round-trip testing locally.

### Byte-exact binary round-trip

Object content is stored from the request's **verbatim bytes** (`raw_body`) in a
byte-exact blob store keyed by bucket/key; the collection holds metadata only.
Binary uploads (images, gzip streams, anything non-JSON) therefore round-trip
exactly — GET returns the same bytes, with the `Content-Type` captured from the
upload's `Content-Type` header (`application/octet-stream` by default).

### ListObjectsV2 pagination

ListObjectsV2 supports S3 cursor pagination:

- **Page size:** `max-keys` (S3 default `1000`; `0`/non-positive disables paging).
- **Cursor:** `continuation-token` — the opaque token echoed from the previous
  page's `<NextContinuationToken>`.
- When more pages remain, the response includes `<IsTruncated>true</IsTruncated>`
  and `<NextContinuationToken>`, plus `<KeyCount>` for `list-type=2` requests.

Prefix filtering (`prefix=...`) is applied **before** pagination, as in real S3.

### Multipart upload

The real S3 multipart upload protocol, stateful on the object store:

| Method | Route | Description |
|--------|-------|-------------|
| POST | `/{bucket}/{key}?uploads` | CreateMultipartUpload → XML `<UploadId>` |
| PUT | `/{bucket}/{key}?partNumber=N&uploadId=...` | UploadPart → `ETag` header (quoted MD5 hex of the part bytes) |
| GET | `/{bucket}/{key}?uploadId=...` | ListParts XML (`max-parts` / `part-number-marker` paging) |
| POST | `/{bucket}/{key}?uploadId=...` | CompleteMultipartUpload (XML body listing the parts) |
| DELETE | `/{bucket}/{key}?uploadId=...` | AbortMultipartUpload → 204 |

Semantics enforced like the real service:

- **Part numbers** must be integers in `1..10000` (else `400 InvalidArgument`),
  and parts may be uploaded **out of order**; re-uploading a part number
  replaces its bytes (the newest upload wins).
- **Completion validates the listed parts**: a part number that was never
  uploaded — or whose `<ETag>` does not match — is `400 InvalidPart`; a
  non-ascending part list is `400 InvalidPartOrder`; an unparseable body is
  `400 MalformedXML`. On success the parts are assembled **in ascending
  part-number order** into the object (200 with
  `<CompleteMultipartUploadResult>`), and the upload is torn down — later
  part/complete/list calls get `404 NoSuchUpload`.
- **Abort** discards every part and creates nothing: the object key stays
  absent (`404 NoSuchKey` on GET).
- **ListParts** returns the parts in ascending part-number order with the
  real paging (`max-parts`, default 1000; `part-number-marker` →
  `<NextPartNumberMarker>`/`<IsTruncated>`).

Documented deviations: the 5 MiB minimum part size is **not** enforced so
small chunks can be exercised in local tests.

ListObjectsV2 also honors the real S3 list params:

- **`start-after=...`** — list keys lexicographically after the given key
  (ListObjectsV2 only; echoed as `<StartAfter>`).
- **`delimiter=...`** — keys sharing the prefix up to and including the first
  delimiter occurrence roll up into `<CommonPrefixes>` entries (echoed as
  `<Delimiter>`).
- **`marker=...`** — ListObjects V1 (requests without `list-type=2`): list
  keys lexicographically after the given one (echoed as `<Marker>`).
- **`encoding-type=url`** — percent-encode keys, prefixes, delimiter,
  `start-after` and `marker` in the response (echoed as `<EncodingType>`).
  Any other value returns a `400 InvalidArgument` XML error, like real S3.
- **`fetch-owner=true`** — ListObjectsV2: include an `<Owner>` element in
  each `<Contents>` entry.

Keys and common prefixes are returned in ascending lexicographic order, and
all list filters are applied before pagination, as in real S3.

All XML responses use the correct S3 namespace:
`http://s3.amazonaws.com/doc/2006-03-01/`.

### Conditional requests

`GET`/`HEAD` honor `If-Match`, `If-None-Match`, `If-Modified-Since`, and
`If-Unmodified-Since`, evaluated fail-closed in that order. A matching
`If-None-Match` or `If-Modified-Since` on a read is `304 Not Modified` with
an empty body; any other failed precondition is `412 PreconditionFailed`
XML carrying `<Condition>` and `<Key>`. `PUT`/`DELETE` honor the ETag
conditions only, including `*`; timestamp conditions are ignored on writes.
`If-None-Match` suppresses `If-Modified-Since` and `If-Match` suppresses
`If-Unmodified-Since`, per RFC 7232. Malformed or empty validators are
ignored rather than rejected.

Two documented deviations: weak validators (`W/"..."`) compare as strong,
and a `DELETE` or `GET`/`HEAD` against a missing bucket is `204`/`NoSuchKey`
where real S3 returns `NoSuchBucket`.

### User metadata

Request headers with the `x-amz-meta-` prefix are stored with the object
and echoed on `GET` and `HEAD` with status `200`. They are not returned on
error responses or on `ListObjectsV2`, matching real S3.

For multipart uploads, metadata is captured at `CreateMultipartUpload` and
propagated at `CompleteMultipartUpload`; `UploadPart` metadata is ignored. A
`PUT` without metadata clears whatever was stored before.

Validation rejects `\r`, `\n`, NUL, and other C0 bytes except TAB with
`400 InvalidArgument`, and caps total user metadata at 2048 bytes with
`400 MetadataTooLarge`. Suffixes are lowercased and the first occurrence
wins. Response headers are emitted with the adapter's own casing rather
than Go's canonical form, because real S3 sends them lowercase and SDKs
preserve the suffix case after stripping the prefix.

### Streaming uploads (aws-chunked)

A default SDK `PutObject` signs its payload with
`STREAMING-AWS4-HMAC-SHA256-PAYLOAD` and wraps the bytes in
`Content-Encoding: aws-chunked` framing. The engine decodes that framing
before rules, profiles, and handlers run, so the adapter stores the object
bytes. `Content-Encoding` and `x-amz-content-sha256` pass through untouched,
since SigV4 signs them.

Framing that is malformed, truncated, or over the limits below returns
`400 IncompleteBody`; decoded output over `max_body_bytes` returns `413`.
Limits are 4 KiB per chunk or trailer line, 10,000 data chunks, and 32
trailers totalling 8 KiB. `x-amz-decoded-content-length` is verified when
exactly one valid value is present and ignored otherwise.

Two documented deviations: per-chunk signatures are not verified (the
header signature is), and streaming checksum trailers are discarded.

## Auth — AWS Signature Version 4 (SigV4), verified for real

Amazon S3 uses **AWS Signature Version 4** (SigV4) for authentication. This
adapter **recomputes the signature**: the canonical request is rebuilt from
the incoming request (method, RFC 3986-encoded path, sorted/encoded query,
signed headers, hashed payload), the string-to-sign is formed with the
`X-Amz-Date` header and the Credential scope, and the signing key
`HMAC(HMAC(HMAC(HMAC("AWS4"+secret, date), region), service), "aws4_request")`
is derived from the documented synthetic secret. A real SDK
(`aws-sdk-go`, `boto3`, ...) configured with the credentials below produces
signatures that verify against this adapter.

### Synthetic credentials (documented constants)

```
Access key ID:     AKIAIOSFODNN7EXAMPLE
Secret access key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
```

These are the long-public example credentials from the AWS documentation —
no real account backs them. Configure your SDK's static-credential provider
with this pair and point the endpoint at the stunt service.

### Verification scheme

Header auth (`Authorization: AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20260120/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-date, Signature=<hex>`):

1. **Structure**: `Credential` (`<AK>/<YYYYMMDD>/<region>/s3/aws4_request`),
   `SignedHeaders`, and a hex `Signature` must be present.
2. **Access key**: must be the documented AKID, else `403 InvalidAccessKeyId`.
3. **Clock window**: `x-amz-date` is required and must be within ±15 minutes
   of the adapter clock (the engine's injectable clock), else
   `403 RequestTimeTooSkewed`.
4. **Payload hash**: the `x-amz-content-sha256` header (when present and not
   `UNSIGNED-PAYLOAD`/`STREAMING-*`) must equal `sha256` of the verbatim
   request bytes, else `400 XAmzContentSHA256Mismatch`; when absent the hash
   is computed from the raw body.
5. **Signature**: the recomputed hex signature (over the rebuilt canonical
   request, with the canonical headers taken from `SignedHeaders` — `host`
   resolves from the transport Host) must match, else
   `403 SignatureDoesNotMatch`.

Presigned URLs (`GET /{bucket}/{key}?X-Amz-Algorithm=...&X-Amz-Credential=...&X-Amz-Signature=...&X-Amz-Date=...&X-Amz-Expires=...`):

- Same credential/scope checks, plus `X-Amz-Expires` in `1..604800` and the
  expiry window `X-Amz-Date + X-Amz-Expires` checked against the clock
  (expired → `403 AccessDenied` "Request has expired").
- The canonical query for verification includes all query parameters
  **except** `X-Amz-Signature` itself; the payload hash defaults to
  `UNSIGNED-PAYLOAD` (an `X-Amz-Content-Sha256` query parameter overrides it).

### Known limitations

- The adapter sees the **decoded** path and query, so the canonical URI and
  query string are rebuilt by re-encoding the decoded values. Duplicate
  query keys and non-canonical encodings in the original wire request cannot
  be distinguished.
- The RFC 1123 `Date` header fallback is not parsed; `x-amz-date` is required.
- Interior whitespace collapsing in canonical header values is not applied.

### Auth errors

Requests without valid auth return S3-shaped **XML** errors:

```xml
<Error>
  <Code>SignatureDoesNotMatch</Code>
  <Message>The request signature we calculated does not match...</Message>
  <RequestId>...</RequestId>
</Error>
```

Missing `Credential`/`SignedHeaders`/`Signature` components yield `AccessDenied`;
a malformed credential yields `AuthorizationHeaderMalformed`; presigned URLs
with bad `X-Amz-*` parameters yield `AuthorizationQueryParametersError`; an
unknown access key yields `InvalidAccessKeyId`; a stale `x-amz-date` yields
`RequestTimeTooSkewed`; a lying `x-amz-content-sha256` yields `XAmzContentSHA256Mismatch`
(HTTP 400). Other auth failures return HTTP `403`.

### Clock-derived response data

- **ETag** is content-derived: the quoted MD5 hex digest of the object's
  verbatim bytes, as in real S3. Multipart objects use
  `md5(concat part-md5 binaries)-N`.
- **Last-Modified** (GET/HEAD headers, RFC 1123) and `<LastModified>` (XML,
  ISO 8601 with milliseconds) derive from the engine clock at upload time.
- Bucket `<CreationDate>` derives from the clock as well.

### Example

The signatures below are placeholders — compute real ones with your SDK, the
AWS CLI (`--endpoint-url`), or any SigV4 signer using the documented
credentials.

```bash
# Upload an object with SigV4 auth (signature computed by your signer)
curl -X PUT "http://localhost:PORT/mybucket/test.txt" \
  -H "Authorization: AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20260120/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=<computed>" \
  -H "x-amz-date: 20260120T000000Z" \
  -H "x-amz-content-sha256: <sha256-of-body>" \
  -H "Content-Type: text/plain" \
  -d '{"hello": "world"}'

# List objects
curl "http://localhost:PORT/mybucket?list-type=2"

# Without auth → 403 XML error
curl "http://localhost:PORT/mybucket?list-type=2"
# → <Error><Code>MissingSecurityHeader</Code>...</Error>

# Paginated listing
curl "http://localhost:PORT/mybucket?list-type=2&max-keys=10&continuation-token=<NextContinuationToken>"

# Binary round-trip (bytes stored verbatim, ETag = quoted MD5 of the bytes)
curl -X PUT "http://localhost:PORT/mybucket/photo.jpg" \
  -H "Authorization: AWS4-HMAC-SHA256 ..." \
  -H "Content-Type: image/jpeg" \
  --data-binary @photo.jpg
curl "http://localhost:PORT/mybucket/photo.jpg" -H "Authorization: ..." > out.jpg  # byte-identical

# Multipart upload (parts may arrive out of order)
curl -X POST "http://localhost:PORT/mybucket/big.bin?uploads" -H "Authorization: ..." \
  -H "x-amz-date: 20260120T000000Z"
# → <InitiateMultipartUploadResult>...<UploadId>mpu_1</UploadId></InitiateMultipartUploadResult>
curl -X PUT "http://localhost:PORT/mybucket/big.bin?partNumber=1&uploadId=mpu_1" \
  -H "Authorization: ..." --data-binary @part1.bin        # → ETag: "md5-of-part1"
curl -X POST "http://localhost:PORT/mybucket/big.bin?uploadId=mpu_1" \
  -H "Authorization: ..." \
  -d '<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>"..."</ETag></Part></CompleteMultipartUpload>'
# → <CompleteMultipartUploadResult>...<ETag>"md5-of-part-md5s-1"</ETag>...</CompleteMultipartUploadResult>
```

## Error responses

All errors use S3-shaped XML:

| Code | HTTP | When |
|------|------|------|
| `MissingSecurityHeader` | 403 | No `Authorization` header or presigned params |
| `AccessDenied` | 403 | SigV4 header missing `Credential`/`SignedHeaders`/`Signature`; expired presigned URL; missing/invalid `x-amz-date` |
| `AuthorizationHeaderMalformed` | 403 | Credential not `<AK>/YYYYMMDD/region/s3/aws4_request` |
| `AuthorizationQueryParametersError` | 403 | Invalid presigned `X-Amz-*` query params |
| `SignatureDoesNotMatch` | 403 | Recomputed signature does not match (wrong secret, tampered request, non-hex signature) |
| `InvalidAccessKeyId` | 403 | Access key is not the documented synthetic AKID |
| `RequestTimeTooSkewed` | 403 | `x-amz-date` outside the ±15-minute window |
| `XAmzContentSHA256Mismatch` | 400 | `x-amz-content-sha256` header does not match the body bytes |
| `InvalidArgument` | 400 | `encoding-type` other than `url` on a list request; invalid `x-amz-content-sha256`; `partNumber` outside `1..10000`; an `x-amz-meta-*` name is empty or its value holds a rejected control byte |
| `InvalidPart` | 400 | CompleteMultipartUpload lists a part that was never uploaded, or whose ETag does not match |
| `InvalidPartOrder` | 400 | CompleteMultipartUpload part list is not in ascending order |
| `MalformedXML` | 400 | CompleteMultipartUpload body is not valid `CompleteMultipartUpload` XML |
| `MetadataTooLarge` | 400 | `x-amz-meta-*` exceeds 2048 bytes total |
| `IncompleteBody` | 400 | `aws-chunked` framing is malformed, truncated, or over the decoder limits |
| `PreconditionFailed` | 412 | An `If-Match`/`If-None-Match`/`If-Unmodified-Since`/`If-Modified-Since` condition did not hold |
| `MethodNotAllowed` | 405 | POST to an object without `?uploads`/`?uploadId` |
| `NoSuchBucket` | 404 | Bucket doesn't exist |
| `NoSuchKey` | 404 | Object key doesn't exist |
| `NoSuchUpload` | 404 | Unknown/completed/aborted `uploadId` |
| `BucketAlreadyOwnedByYou` | 409 | Bucket already exists on PUT |
| `BucketNotEmpty` | 409 | `DELETE /{bucket}` on a bucket that still contains objects or an in-progress multipart upload |
| `NotImplemented` | 501 | any `?subresource` this simulator does not implement, and any `x-id` naming an operation it does not route |
| `InvalidRequest` | 400 | `?partNumber` without an `uploadId`, or `x-id=UploadPart` / `x-id=AbortMultipartUpload` without the `uploadId` it needs |

## API version

```
api:
  name: "Amazon S3 API"
  version: "2006-03-01"
```

CopyObject rejects source conditions and source version selection with `NotImplemented`. Tagging, ACL, and encryption options are outside this simulation.

DeleteObjects validates the entire SDK Object/Key XML envelope before deleting anything. Keys support named XML entities and numeric character references, including carriage returns and line feeds. Send a valid `Content-MD5` or the SDK's `x-amz-checksum-crc32`. Namespace prefixes and fields beyond Key on each Object are outside this simulation.

Presigned PUT accepts CRC32 checksum query parameters for SDK compatibility without verifying the checksum value.
