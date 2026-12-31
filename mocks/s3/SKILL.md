---
name: s3-mock
description: Test code that uses S3-compatible object storage against a free local mock instead of a real store. Use when a test needs buckets, objects, multipart upload, presigned URLs or SigV4-signed requests, or needs slow reads, SlowDown throttling, forced errors or missing keys on demand. Not for AWS S3 with IAM, bucket policies, versioning or events (a paid pack).
license: Apache-2.0
metadata:
  saphan.origin: mock-studio
  saphan.contract: mocks.adapter/v1
  saphan.mock: s3-mock
---

# S3 mock

A mock of the S3 REST API as open-source compatible stores speak it, written for the
`mocks.adapter/v1` contract (`spec/MOCK_ADAPTER_V1.md`). Standard library only. The core opens one
scope per run: one HTTP listener with its own buckets, its own settings and its own events.

## Start it

From `mocks/s3`:

<!-- example serve from=skill -->
```
go run ./cmd/s3-mock serve --control 127.0.0.1:9100
```

The control endpoint (`/_mock/v1/...`, spec §4) is for the core, not for tests. A core opens a scope
(`POST /_mock/v1/scopes`) and hands your code the listener's host and port. Check the mock yourself
with the conformance suite, from the repository root, while it runs:

<!-- example conformance -->
```
go -C conformance run ./cmd/mocks-conformance --control http://127.0.0.1:9100
```

## Worked example: put an object, read it, see it throttled

Run from any directory, with the mock serving on `127.0.0.1:9100`. The requests are signed by `curl --aws-sigv4`
with the fictional default credentials; the first command opens the run, whose S3 endpoint is then
`http://127.0.0.1:18080`.

<!-- example open-a-run ports=18080 -->
```
curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes -d '{"run_id":"demo-run","listener":{"protocol":"http","host":"127.0.0.1","port":18080}}'
```

```output
{"listener":{"protocol":"http","host":"127.0.0.1","port":18080},"run_id":"demo-run"}
```

Create a bucket and put an object (the body is `hello`; its `ETag` is the MD5 `5d41402abc4b2a76b9719d911017c592`):

<!-- example put-an-object -->
```
curl -s -o /dev/null -w '%{http_code}\n' -X PUT --user AKIAEXAMPLEKEY000001:exampleSecretAccessKey0000000000EXAMPLEKEY --aws-sigv4 aws:amz:us-east-1:s3 http://127.0.0.1:18080/acme-example-data
curl -s -o /dev/null -w '%{http_code}\n' -X PUT --user AKIAEXAMPLEKEY000001:exampleSecretAccessKey0000000000EXAMPLEKEY --aws-sigv4 aws:amz:us-east-1:s3 -H 'x-amz-content-sha256: UNSIGNED-PAYLOAD' --data-binary 'hello' http://127.0.0.1:18080/acme-example-data/greeting.txt
```

```output
200
200
```

Read it back:

<!-- example get-the-object -->
```
curl -s --user AKIAEXAMPLEKEY000001:exampleSecretAccessKey0000000000EXAMPLEKEY --aws-sigv4 aws:amz:us-east-1:s3 http://127.0.0.1:18080/acme-example-data/greeting.txt
```

```output
hello
```

Throttle the run with the `slow_down` setting; the same read now answers `503` (S3's `SlowDown`):

<!-- example throttle-the-run -->
```
curl -s -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -d '{"slow_down":true}' > /dev/null
curl -s -o /dev/null -w '%{http_code}\n' --user AKIAEXAMPLEKEY000001:exampleSecretAccessKey0000000000EXAMPLEKEY --aws-sigv4 aws:amz:us-east-1:s3 http://127.0.0.1:18080/acme-example-data/greeting.txt
curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes/demo-run/reset
```

```output
503
```

## Point your code at it

- Endpoint: `http://<listener host>:<port>`, **path-style** addressing (`/<bucket>/<key>`); no virtual-host style.
- Region: any (`us-east-1`); service `s3`. Sign with SigV4, header or query (presigned).
- Credentials: the scope's settings `access_key_id` and `secret_access_key`. The defaults are the
  fictional `AKIAEXAMPLEKEY000001` and a fictional secret; set both per run, never use a real key.
- Use fictional bucket names such as `acme-example-data`.
- Send `x-amz-content-sha256` (the body's hex SHA-256, or `UNSIGNED-PAYLOAD`). `aws-chunked` streaming
  bodies are refused `501 NotImplemented`. Signed requests must be within 15 minutes of the mock's clock.

## What it serves

| S3 call | notes |
|---|---|
| ListBuckets, CreateBucket, HeadBucket, DeleteBucket | `BucketNotEmpty` while objects remain |
| PutObject, GetObject, HeadObject, DeleteObject | `ETag` is the body's MD5; `Content-MD5` checked (`BadDigest`, `InvalidDigest`); `Range` with `206` and `416 InvalidRange` |
| ListObjects (v1) and ListObjectsV2 | `prefix`, `delimiter`, `max-keys`, `start-after`, `continuation-token` |
| CreateMultipartUpload, UploadPart, CompleteMultipartUpload, AbortMultipartUpload | ETag `<md5 of part md5s>-<n>`; every part but the last must reach `min_part_bytes` (`EntityTooSmall`) |
| presigned GET and PUT | `X-Amz-*` query signature, `X-Amz-Expires` enforced |

Errors are S3's XML (`<Error><Code>…</Code><Message>…</Message>…`): `NoSuchKey`, `NoSuchBucket`,
`NoSuchUpload`, `InvalidPart`, `SignatureDoesNotMatch`, `InvalidAccessKeyId`, `AccessDenied`,
`RequestTimeTooSkewed`, `SlowDown`, and more. Not served: CopyObject, DeleteObjects, versioning,
policies, IAM, events, virtual-host addressing (`501 NotImplemented`).

## Scenarios (settings)

Set them on a run (`PUT /_mock/v1/scopes/<run_id>/settings`); `reset` returns them to the defaults.

| setting | default | effect |
|---|---|---|
| `get_latency_ms` | 0 | every GetObject waits this long (slow read) |
| `slow_down` | false | every request answers `503 SlowDown` |
| `error_status` | 0 | every request answers this status (0, 400, 403, 404, 409, 500, 501, 503) |
| `missing_key_prefix` | "" | GET and HEAD of keys with this prefix answer `NoSuchKey` |
| `min_part_bytes` | 5242880 | smallest non-final multipart part |
| `access_key_id`, `secret_access_key` | fictional | the credentials the scope verifies |

Faults apply before authentication, so they show on any call. Each emits `fault.injected`, and the
`response.sent` event carries `outcome: fault` and `fault: <setting>`.

## What it never exposes

Events carry only `bucket`, `key` and `operation` in clear. Object bodies, the secret access key, the
`Authorization` header and presigned signatures appear in no event and in no log line: the access log
lists header and query-parameter names, never values.

## Verify the mock itself

From `mocks/s3`:

<!-- example test-the-mock from=skill -->
```
go test -count=1 ./...
```
