---
name: oidc-mock
description: Test that your code signs a person in correctly without a real identity provider. Runs an OpenID Connect and OAuth 2.0 provider per test run (authorization code with PKCE, client credentials, refresh, discovery, JWKS, userinfo) that signs real RS256 tokens; verify them against the JWKS, assert on events, and inject expired tokens, a revoked client or a slow token endpoint. Use when code under test logs a user in, calls an API with a bearer token, or refreshes a session.
license: Apache-2.0
metadata:
  saphan.origin: mock-studio
  saphan.contract: mocks.adapter/v1
  saphan.mock: oidc-mock
---

# oidc-mock: an identity provider for tests

Your code sends a person to `/authorize`, takes the code back and redeems it at `/token`; this mock answers
as a provider does and signs what it issues. Each **run** has its own listener, its own test clients (with
fresh secrets), its own test users and its own codes, so two runs never see each other's tokens. Nothing it
does is real: use it for tests only. All names below are fictional (`@acme-example.test`).

**Which mock?** Take `mocks/oauth2` when you only need client credentials and a key set. Take this one when
a person signs in (authorization code with PKCE), when you need ID tokens, userinfo, refresh or the OpenID
discovery document.

## Start it

<!-- example serve requires=node,npm -->
```
cd mocks/oidc   # from the repository root; Node 22.12 or newer
npm ci
npm run build
node dist/src/main.js serve --control 127.0.0.1:19100
```

The control endpoint (`/_mock/v1`, `spec/MOCK_ADAPTER_V1.md` section 4) is for the core and for setup. Your
code under test talks to the **listener** of its run. The mock refuses any host that is not loopback. The
signing key is made in memory at start and is never written anywhere.

## Open a run

`POST /_mock/v1/scopes` with `{"run_id": "<run>", "listener": {"protocol": "http", "host": "127.0.0.1", "port": 0}}`
(`port: 0` lets the mock choose; the core assigns one in real use). The `201` answer carries the listener and
`clients`: `{"test-client": {"client_id": ..., "client_secret": ...}}`. **That answer and
`GET /_mock/v1/scopes/<run>/clients` are the only places a secret is shown.** Setting `clients` or resetting the
run makes new secrets; a reset also withdraws the codes and refresh tokens, and userinfo refuses the access
tokens issued before it. Close with `DELETE /_mock/v1/scopes/<run>`.

## What it speaks

The issuer is `http://<host>:<port>` of the run's listener.

| path | what |
|---|---|
| `GET /.well-known/openid-configuration` | discovery (OIDC Discovery 1.0), with `iss` response parameter support (RFC 9207) |
| `GET /jwks.json` | the public key (RS256, `kid` is the RFC 7638 thumbprint) |
| `GET /authorize` | authorization code with PKCE, `S256` only; signs in the user named by `login_hint`, else the first user, and redirects with `code`, `state` and `iss`; there is no login page |
| `POST /token` | `authorization_code`, `client_credentials`, `refresh_token`; client authentication by `client_secret_basic` or `client_secret_post` |
| `GET`/`POST /userinfo` | `sub`, and `name`, `preferred_username` (scope `profile`) or `email` (scope `email`) |

Access tokens and ID tokens are signed JWTs. An authorization code is single use and is bound to the client, the
redirect URI and the PKCE challenge. A refresh token is replaced each time it is used. A redirect URI must match
one of the `redirect_uris` exactly, except that a loopback address may use another port (RFC 8252 section 7.3).

**Refusals you can rely on** (each is tested), in the protocol's own form (RFC 6749 section 5.2, OIDC Core 3.1.2.6):

- a wrong or revoked client, or a wrong secret: `401 invalid_client` (the same answer for an unknown client);
- a wrong or missing PKCE verifier, a reused or unknown code, another redirect URI, an expired or replaced refresh token, a code or refresh token of a user the `users` setting no longer lists: `400 invalid_grant`;
- `plain` PKCE, a missing challenge, a bad `response_type`: an error redirected to the client's redirect URI with its `state`; an unknown client or an unregistered redirect URI is shown at once and never redirected;
- an unknown `grant_type`: `unsupported_grant_type`; a refresh asking for more scope: `invalid_scope`;
- at userinfo, a bad, expired or foreign access token, an ID token, a token of a closed run or from before a reset, a token of a user the `users` setting no longer lists, and a client credentials token that asked for `openid` (it stands for no user): `401 invalid_token`;
- at userinfo, an access token without the `openid` scope: `403 insufficient_scope`.

## Settings (set with `PUT /_mock/v1/scopes/<run>/settings`, undone by `POST .../reset`)

| setting | type, default | effect |
|---|---|---|
| `token_expired` | boolean, `false` | every token (access, ID, refresh) is issued already expired; a refresh then gets `invalid_grant` |
| `revoked_clients` | string, `""` | comma-separated client names answered `invalid_client` at the token endpoint |
| `token_delay_ms` | integer 0..10000, `0` | the token endpoint waits this long before it answers; other endpoints are not delayed |
| `clients` | string, `test-client` | 1 to 8 client names; each gets a new secret, shown only by the control surface |
| `users` | string, `alice` | 1 to 8 user names; `login_hint` picks one |
| `redirect_uris` | string, `http://127.0.0.1:8080/callback` | the redirect URIs every client may use |
| `error_status` | integer 0 or 400..599, `0` | every request is answered with this status (`server_error`) |

A setting that changes an answer also emits `fault.injected` (`token_delay_ms`, `error_status`). A request
with any bad entry is refused whole (`setting-unknown`, `setting-type-invalid`, `setting-out-of-range`).

## Events (`GET /_mock/v1/events?run_id=<run>`, server-sent events)

Every call emits `request.received` and `response.sent` with the run's correlation id (the trace-id of a
`traceparent` you send, else a fresh one). `payload.fields` holds only `method`, `path`, `grant_type`,
`client_id` and `scope`. Also `fault.injected`, `scenario.set` (names the settings, never values),
`scope.opened`, `scope.reset`, `scope.closed` and `scope.mismatch`.

**No secret is logged or exported**: a client secret, an authorization code, a PKCE verifier or challenge, a
token, an `Authorization` header and a query string never reach the log, stdout, stderr or an event.

## Worked example

Sign a user in with PKCE, verify the ID token against the JWKS, call userinfo, refresh, and see a wrong secret refused.

<!-- example sign-a-user-in requires=node -->
```sh
node --input-type=module - <<'EXAMPLE'
import { createHash, createPublicKey, createVerify, randomBytes } from "node:crypto";

const CONTROL = "http://127.0.0.1:19100";
const json = (res) => res.json();
const put = (path, body) => fetch(CONTROL + "/_mock/v1" + path, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });

const run = await json(await fetch(CONTROL + "/_mock/v1/scopes", {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ run_id: "demo-run-1", listener: { protocol: "http", host: "127.0.0.1", port: 0 } }),
}));
const issuer = `http://${run.listener.host}:${run.listener.port}`;
const { client_id, client_secret } = run.clients["test-client"];
const basic = "Basic " + Buffer.from(`${client_id}:${client_secret}`).toString("base64");
const redirect = "http://127.0.0.1:8080/callback";

// 1. The relying party sends the person to /authorize with a PKCE challenge.
const verifier = randomBytes(32).toString("base64url");
const challenge = createHash("sha256").update(verifier).digest("base64url");
const query = new URLSearchParams({
  response_type: "code", client_id, redirect_uri: redirect, scope: "openid profile email offline_access",
  state: "state-1", nonce: "nonce-1", code_challenge: challenge, code_challenge_method: "S256",
});
const authorized = await fetch(`${issuer}/authorize?${query}`, { redirect: "manual" });
const back = new URL(authorized.headers.get("location"));
if (back.searchParams.get("state") !== "state-1") throw new Error("state was not returned");

// 2. It redeems the code with the verifier.
const form = (fields) => ({ method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded", Authorization: basic }, body: new URLSearchParams(fields) });
const tokens = await json(await fetch(`${issuer}/token`, form({
  grant_type: "authorization_code", code: back.searchParams.get("code"), redirect_uri: redirect, code_verifier: verifier,
})));

// 3. It verifies the ID token against the JWKS, as a real relying party does.
const { keys } = await json(await fetch(`${issuer}/jwks.json`));
const [head, body, signature] = tokens.id_token.split(".");
const valid = createVerify("RSA-SHA256").update(`${head}.${body}`).verify(createPublicKey({ key: keys[0], format: "jwk" }), Buffer.from(signature, "base64url"));
const claims = JSON.parse(Buffer.from(body, "base64url"));
if (!valid || claims.iss !== issuer || claims.aud !== client_id || claims.nonce !== "nonce-1") throw new Error("the ID token is not good");

// 4. userinfo and refresh.
const info = await json(await fetch(`${issuer}/userinfo`, { headers: { Authorization: `Bearer ${tokens.access_token}` } }));
if (info.sub !== "alice") throw new Error("unexpected user");
const refreshed = await json(await fetch(`${issuer}/token`, form({ grant_type: "refresh_token", refresh_token: tokens.refresh_token })));
if (!refreshed.access_token) throw new Error("refresh failed");

// 5. A wrong client secret is refused in the protocol's own form.
const refused = await fetch(`${issuer}/token`, { ...form({ grant_type: "client_credentials" }), headers: { "Content-Type": "application/x-www-form-urlencoded", Authorization: "Basic " + Buffer.from(`${client_id}:wrong`).toString("base64") } });
if (refused.status !== 401 || (await refused.json()).error !== "invalid_client") throw new Error("a wrong secret was not refused");

// 6. A failure path: tokens issued already expired.
await put("/scopes/demo-run-1/settings", { token_expired: true });
const expired = await json(await fetch(`${issuer}/token`, form({ grant_type: "client_credentials" })));
if (expired.expires_in !== 0) throw new Error("the token was not issued expired");

await fetch(CONTROL + "/_mock/v1/scopes/demo-run-1", { method: "DELETE" });
console.log("signed in", info.sub);
EXAMPLE
```

```output
signed in alice
```

## Check the mock itself

```
# from the repository root (not from mocks/oidc)
npm --prefix mocks/oidc ci
npm --prefix mocks/oidc test
go -C conformance run ./cmd/mocks-conformance --manifest ../mocks/oidc/mocks.manifest.json
```

The third command is the judge and needs the mock from "Start it" to be running on `127.0.0.1:19100`.

## Limits (read before trusting a green run)

- The conformance suite drives the control surface, the scopes, the events and one `http` setting effect
  (`error_status`); every other behaviour, the protocol flows among them, is proved by this mock's own tests.
- One RS256 key serves every run of one mock process; an access token carries its run's issuer and a value made fresh for the run, so userinfo of another run refuses it, also a later run on the same port.
- There is no login page, consent, or password: `/authorize` signs in a user at once. No dynamic client
  registration, no `request` objects, no `prompt`, no `max_age`, no logout, no introspection or revocation
  endpoints, no PKCE `plain`, no implicit or hybrid flow, no public clients (every client has a secret).
- Codes and refresh tokens are kept in memory; a refresh token lives 24 hours, a code is used once and has no clock.
- Not here: SAML, a real user directory, any contact with a real identity provider.
