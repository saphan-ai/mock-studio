import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { atHash, verifyWithJwk } from "../src/crypto.js";
import { REDIRECT, authorize, basic, codeFlow, ctl, decode, getCode, openRun, pkce, refreshClients, secretOf, setSettings, startMock, tokenCall } from "./support.js";
import type { Run } from "./support.js";

let m: Awaited<ReturnType<typeof startMock>>;
let run: Run;

before(async () => {
  m = await startMock();
  run = await openRun(m);
});
after(() => m.mock.stop());

async function jwks(r: Run): Promise<{ keys: any[] }> {
  return (await fetch(`${r.issuer}/jwks.json`)).json() as Promise<{ keys: any[] }>;
}

describe("discovery and keys", () => {
  test("the discovery document names every endpoint under the run's issuer and S256 only", async () => {
    const doc: any = await (await fetch(`${run.issuer}/.well-known/openid-configuration`)).json();
    assert.equal(doc.issuer, run.issuer);
    for (const e of ["authorization_endpoint", "token_endpoint", "userinfo_endpoint", "jwks_uri"]) assert.ok(String(doc[e]).startsWith(run.issuer), e);
    assert.deepEqual(doc.code_challenge_methods_supported, ["S256"]);
    assert.ok(doc.grant_types_supported.includes("refresh_token"));
  });

  test("a token signed by the mock verifies against its JWKS, and a changed token does not", async () => {
    const flow = await codeFlow(run);
    assert.equal(flow.status, 200);
    const { keys } = await jwks(run);
    assert.equal(keys.length, 1);
    assert.equal(keys[0].alg, "RS256");
    assert.equal(keys[0].d, undefined, "the published key holds no private part");
    for (const t of [flow.body.access_token, flow.body.id_token]) {
      assert.equal(decode(t).header.kid, keys[0].kid);
      assert.ok(verifyWithJwk(t, keys[0]), "verifies");
      const [h, c, s] = t.split(".");
      const forged = `${h}.${Buffer.from(JSON.stringify({ ...decode(t).claims, sub: "mallory" })).toString("base64url")}.${s}`;
      assert.equal(verifyWithJwk(forged, keys[0]), undefined, "a token with changed claims is refused");
      assert.ok(c);
    }
  });
});

describe("authorization code with PKCE", () => {
  test("the ID token carries the issuer, client, nonce and the at_hash of the access token", async () => {
    const flow = await codeFlow(run);
    const id = decode(flow.body.id_token).claims;
    assert.equal(id.iss, run.issuer);
    assert.equal(id.aud, "test-client");
    assert.equal(id.sub, "alice");
    assert.equal(id.nonce, "n-1");
    assert.equal(id.at_hash, atHash(flow.body.access_token));
    assert.ok(id.exp > id.iat);
    assert.equal(flow.body.token_type, "Bearer");
  });

  test("the redirect carries state and iss, and a wrong login_hint is access_denied", async () => {
    const { challenge } = pkce();
    const ok = new URL((await authorize(run, challenge)).headers.get("location") as string);
    assert.equal(ok.searchParams.get("state"), "st-1");
    assert.equal(ok.searchParams.get("iss"), run.issuer);
    const denied = new URL((await authorize(run, challenge, { login_hint: "nobody" })).headers.get("location") as string);
    assert.equal(denied.searchParams.get("error"), "access_denied");
    assert.equal(denied.searchParams.get("state"), "st-1");
  });

  test("a bad response_type is redirected to the client with unsupported_response_type and its state", async () => {
    const res = await authorize(run, pkce().challenge, { response_type: "token" });
    assert.equal(res.status, 302);
    const back = new URL(res.headers.get("location") as string);
    assert.equal(back.origin + back.pathname, REDIRECT);
    assert.equal(back.searchParams.get("error"), "unsupported_response_type");
    assert.equal(back.searchParams.get("state"), "st-1");
  });

  test("plain PKCE is refused, and so is a request with no challenge", async () => {
    const { challenge } = pkce();
    const plain = new URL((await authorize(run, challenge, { code_challenge_method: "plain" })).headers.get("location") as string);
    assert.equal(plain.searchParams.get("error"), "invalid_request");
    assert.match(plain.searchParams.get("error_description") ?? "", /S256/);
    const none = new URL((await authorize(run, "")).headers.get("location") as string);
    assert.equal(none.searchParams.get("error"), "invalid_request");
  });

  test("an unknown client or an unregistered redirect_uri is shown as an error and never redirected", async () => {
    const { challenge } = pkce();
    const a = await authorize(run, challenge, { client_id: "stranger" });
    assert.equal(a.status, 400);
    assert.equal(((await a.json()) as any).error, "invalid_request");
    const b = await authorize(run, challenge, { redirect_uri: "https://evil.example/cb" });
    assert.equal(b.status, 400);
    assert.equal(b.headers.get("location"), null);
  });

  test("a loopback redirect may use another port, and no other host may", async () => {
    const { challenge } = pkce();
    assert.equal((await authorize(run, challenge, { redirect_uri: "http://127.0.0.1:55555/callback" })).status, 302);
    assert.equal((await authorize(run, challenge, { redirect_uri: "http://127.0.0.1:55555/other" })).status, 400);
  });

  test("a wrong PKCE verifier is refused with invalid_grant", async () => {
    const { challenge } = pkce();
    const code = await getCode(run, challenge);
    const res = await tokenCall(run, { grant_type: "authorization_code", code, redirect_uri: REDIRECT, code_verifier: pkce().verifier }, basic("test-client", secretOf(run)));
    assert.equal(res.status, 400);
    assert.equal(((await res.json()) as any).error, "invalid_grant");
  });

  test("a missing PKCE verifier is refused with invalid_grant", async () => {
    const { challenge } = pkce();
    const code = await getCode(run, challenge);
    const res = await tokenCall(run, { grant_type: "authorization_code", code, redirect_uri: REDIRECT }, basic("test-client", secretOf(run)));
    assert.equal(res.status, 400);
    assert.equal(((await res.json()) as any).error, "invalid_grant");
  });

  test("a code that was refused once cannot be tried again with the right verifier", async () => {
    const { verifier, challenge } = pkce();
    const code = await getCode(run, challenge);
    const form = { grant_type: "authorization_code", code, redirect_uri: REDIRECT };
    const auth = basic("test-client", secretOf(run));
    assert.equal((await tokenCall(run, { ...form, code_verifier: pkce().verifier }, auth)).status, 400);
    assert.equal((await tokenCall(run, { ...form, code_verifier: verifier }, auth)).status, 400);
  });

  test("a reused code is refused with invalid_grant and withdraws the refresh token it produced", async () => {
    const first = await codeFlow(run);
    assert.equal(first.status, 200);
    const again = await tokenCall(run, { grant_type: "authorization_code", code: first.code, redirect_uri: REDIRECT, code_verifier: first.verifier }, basic("test-client", secretOf(run)));
    assert.equal(again.status, 400);
    assert.equal(((await again.json()) as any).error, "invalid_grant");
    const refreshed = await tokenCall(run, { grant_type: "refresh_token", refresh_token: first.body.refresh_token }, basic("test-client", secretOf(run)));
    assert.equal(((await refreshed.json()) as any).error, "invalid_grant");
  });

  test("a code redeemed with another redirect_uri is refused", async () => {
    const { verifier, challenge } = pkce();
    const code = await getCode(run, challenge);
    const res = await tokenCall(run, { grant_type: "authorization_code", code, redirect_uri: "http://127.0.0.1:8080/elsewhere", code_verifier: verifier }, basic("test-client", secretOf(run)));
    assert.equal(((await res.json()) as any).error, "invalid_grant");
  });
});

describe("client authentication", () => {
  test("a wrong client secret is refused with invalid_client, by Basic and by the form", async () => {
    const form = { grant_type: "client_credentials" };
    const basicRes = await tokenCall(run, form, basic("test-client", "not-the-secret"));
    assert.equal(basicRes.status, 401);
    assert.match(basicRes.headers.get("www-authenticate") ?? "", /^Basic/);
    assert.equal(((await basicRes.json()) as any).error, "invalid_client");
    const postRes = await tokenCall(run, { ...form, client_id: "test-client", client_secret: "not-the-secret" });
    assert.equal(((await postRes.json()) as any).error, "invalid_client");
  });

  test("an unknown client and a wrong secret get the same answer", async () => {
    const a = await (await tokenCall(run, { grant_type: "client_credentials" }, basic("stranger", "x"))).json();
    const b = await (await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", "x"))).json();
    assert.deepEqual(a, b);
  });

  test("the right secret by Basic or by the form gets a token", async () => {
    const secret = secretOf(run);
    assert.equal((await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secret))).status, 200);
    assert.equal((await tokenCall(run, { grant_type: "client_credentials", client_id: "test-client", client_secret: secret })).status, 200);
  });

  test("client credentials sign a token for the client with the requested scope, and no ID or refresh token", async () => {
    const res: any = await (await tokenCall(run, { grant_type: "client_credentials", scope: "reports.read" }, basic("test-client", secretOf(run)))).json();
    const claims = decode(res.access_token).claims;
    assert.equal(claims.sub, "test-client");
    assert.equal(claims.scope, "reports.read");
    assert.equal(res.id_token, undefined);
    assert.equal(res.refresh_token, undefined);
  });

  test("an unknown grant type is unsupported_grant_type and a missing one invalid_request", async () => {
    const auth = basic("test-client", secretOf(run));
    assert.equal(((await (await tokenCall(run, { grant_type: "password" }, auth)).json()) as any).error, "unsupported_grant_type");
    assert.equal(((await (await tokenCall(run, {}, auth)).json()) as any).error, "invalid_request");
  });
});

describe("refresh and userinfo", () => {
  test("a refresh token gives new tokens and is replaced: the old one stops working", async () => {
    const first = await codeFlow(run);
    const auth = basic("test-client", secretOf(run));
    const res = await tokenCall(run, { grant_type: "refresh_token", refresh_token: first.body.refresh_token }, auth);
    assert.equal(res.status, 200);
    const next: any = await res.json();
    assert.notEqual(next.refresh_token, first.body.refresh_token);
    assert.ok(verifyWithJwk(next.access_token, (await jwks(run)).keys[0]));
    const old = await tokenCall(run, { grant_type: "refresh_token", refresh_token: first.body.refresh_token }, auth);
    assert.equal(((await old.json()) as any).error, "invalid_grant");
  });

  test("a refresh token of another client is refused", async () => {
    await setSettings(run, { clients: "test-client,other-client" });
    await refreshClients(run);
    const first = await codeFlow(run);
    const res = await tokenCall(run, { grant_type: "refresh_token", refresh_token: first.body.refresh_token }, basic("other-client", secretOf(run, "other-client")));
    assert.equal(((await res.json()) as any).error, "invalid_grant");
    await setSettings(run, { clients: "test-client" });
    await refreshClients(run);
  });

  test("a refresh may ask for less scope, never more", async () => {
    const first = await codeFlow(run);
    const auth = basic("test-client", secretOf(run));
    const more = await tokenCall(run, { grant_type: "refresh_token", refresh_token: first.body.refresh_token, scope: "openid admin" }, auth);
    assert.equal(((await more.json()) as any).error, "invalid_scope");
    const less = await tokenCall(run, { grant_type: "refresh_token", refresh_token: first.body.refresh_token, scope: "openid" }, auth);
    assert.equal(((await less.json()) as any).scope, "openid");
  });

  test("userinfo answers the signed-in user for a good token and 401 invalid_token for others", async () => {
    const flow = await codeFlow(run);
    const ok: any = await (await fetch(`${run.issuer}/userinfo`, { headers: { Authorization: `Bearer ${flow.body.access_token}` } })).json();
    assert.deepEqual(ok, { sub: "alice", name: "alice", preferred_username: "alice", email: "alice@acme-example.test", email_verified: false });
    for (const header of [undefined, "Bearer nonsense", `Bearer ${flow.body.access_token}x`]) {
      const res = await fetch(`${run.issuer}/userinfo`, header === undefined ? {} : { headers: { Authorization: header } });
      assert.equal(res.status, 401);
      assert.match(res.headers.get("www-authenticate") ?? "", /invalid_token/);
      assert.equal(((await res.json()) as any).error, "invalid_token");
    }
  });

  test("a token from one run is not accepted by another run", async () => {
    const other = await openRun(m, "other");
    const flow = await codeFlow(run);
    const res = await fetch(`${other.issuer}/userinfo`, { headers: { Authorization: `Bearer ${flow.body.access_token}` } });
    assert.equal(res.status, 401);
    const { challenge } = pkce();
    const code = await getCode(run, challenge);
    const wrongRun = await tokenCall(other, { grant_type: "authorization_code", code, redirect_uri: REDIRECT, code_verifier: "x".repeat(43) }, basic("test-client", secretOf(other)));
    assert.equal(((await wrongRun.json()) as any).error, "invalid_grant");
  });
});

describe("scenario settings change what the provider does", () => {
  test("token_expired issues tokens already expired, and a refresh token that is expired gets invalid_grant", async () => {
    await setSettings(run, { token_expired: true });
    const flow = await codeFlow(run);
    assert.equal(flow.status, 200);
    assert.equal(flow.body.expires_in, 0);
    assert.ok(decode(flow.body.access_token).claims.exp < Date.now() / 1000);
    const gone = await fetch(`${run.issuer}/userinfo`, { headers: { Authorization: `Bearer ${flow.body.access_token}` } });
    assert.equal(gone.status, 401);
    const refresh = await tokenCall(run, { grant_type: "refresh_token", refresh_token: flow.body.refresh_token }, basic("test-client", secretOf(run)));
    assert.equal(refresh.status, 400);
    assert.equal(((await refresh.json()) as any).error, "invalid_grant");
    await setSettings(run, { token_expired: false });
    assert.equal((await codeFlow(run)).body.expires_in, 3600);
  });

  test("a revoked client is refused invalid_client at the token endpoint, with the right secret", async () => {
    await setSettings(run, { revoked_clients: "test-client" });
    const res = await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secretOf(run)));
    assert.equal(res.status, 401);
    assert.equal(((await res.json()) as any).error, "invalid_client");
    await setSettings(run, { revoked_clients: "" });
    assert.equal((await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secretOf(run)))).status, 200);
  });

  test("users and login_hint choose who signs in", async () => {
    await setSettings(run, { users: "alice,bob" });
    const flow = await codeFlow(run, { login_hint: "bob" });
    assert.equal(decode(flow.body.id_token).claims.sub, "bob");
    await setSettings(run, { users: "alice" });
  });

  test("error_status answers every request with that status", async () => {
    await setSettings(run, { error_status: 503 });
    const res = await fetch(`${run.issuer}/.well-known/openid-configuration`);
    assert.equal(res.status, 503);
    assert.equal(((await res.json()) as any).error, "server_error");
    await setSettings(run, { error_status: 0 });
  });
});

describe("userinfo takes only a signed-in user's access token of the same open run", () => {
  const userinfo = (r: Run, token: string): Promise<Response> => fetch(`${r.issuer}/userinfo`, { headers: { Authorization: `Bearer ${token}` } });

  async function refused(res: Response, status: number, error: string): Promise<void> {
    assert.equal(res.status, status);
    assert.match(res.headers.get("www-authenticate") ?? "", new RegExp(`^Bearer error="${error}"`));
    assert.equal(((await res.json()) as any).error, error);
  }

  async function clientToken(scope: string): Promise<string> {
    const res = await tokenCall(run, { grant_type: "client_credentials", scope }, basic("test-client", secretOf(run)));
    assert.equal(res.status, 200);
    return ((await res.json()) as any).access_token;
  }

  test("an ID token sent as the bearer token is invalid_token", async () => {
    const flow = await codeFlow(run);
    const res = await userinfo(run, flow.body.id_token);
    assert.match(((await res.clone().json()) as any).error_description, /not an access token/);
    await refused(res, 401, "invalid_token");
  });

  test("a client credentials token without the openid scope is insufficient_scope", async () => {
    await refused(await userinfo(run, await clientToken("")), 403, "insufficient_scope");
  });

  test("a client credentials token that asks for openid is invalid_token, as it stands for no user", async () => {
    await refused(await userinfo(run, await clientToken("openid")), 401, "invalid_token");
  });

  test("a signed-in user's token without the openid scope is insufficient_scope", async () => {
    const flow = await codeFlow(run, { scope: "profile" });
    await refused(await userinfo(run, flow.body.access_token), 403, "insufficient_scope");
  });

  test("a refreshed access token still reads the user's claims", async () => {
    const flow = await codeFlow(run);
    const res = await tokenCall(run, { grant_type: "refresh_token", refresh_token: flow.body.refresh_token }, basic("test-client", secretOf(run)));
    const info = await userinfo(run, ((await res.json()) as any).access_token);
    assert.equal(info.status, 200);
    const claims: any = await info.json();
    assert.deepEqual([claims.sub, claims.name, claims.email], ["alice", "alice", "alice@acme-example.test"]);
  });

  test("a token of a closed run is invalid_token at a later run on the same port", async () => {
    const first = await openRun(m, "closed");
    const flow = await codeFlow(first);
    assert.equal((await ctl(m.control, "DELETE", `/scopes/${first.runId}`)).status, 204);
    const listener = { protocol: "http", host: "127.0.0.1", port: Number(new URL(first.issuer).port) };
    const runId = `${first.runId}-next`;
    assert.equal((await ctl(m.control, "POST", "/scopes", { run_id: runId, listener })).status, 201);
    try {
      await refused(await userinfo(first, flow.body.access_token), 401, "invalid_token");
    } finally {
      await ctl(m.control, "DELETE", `/scopes/${runId}`);
    }
  });

  test("an access token from before a reset is invalid_token, and a new sign-in works", async () => {
    const own = await openRun(m, "reset");
    const earlier = await codeFlow(own);
    assert.equal((await ctl(own.control, "POST", `/scopes/${own.runId}/reset`)).status, 204);
    await refused(await userinfo(own, earlier.body.access_token), 401, "invalid_token");
    await refreshClients(own);
    const later = await codeFlow(own);
    assert.equal((await userinfo(own, later.body.access_token)).status, 200);
  });
});

describe("loopback redirect URIs", () => {
  test("a registered redirect URI on 127.0.0.2 may use another port, and another address may not", async () => {
    await setSettings(run, { redirect_uris: "http://127.0.0.2:8080/callback" });
    try {
      const { challenge } = pkce();
      assert.equal((await authorize(run, challenge, { redirect_uri: "http://127.0.0.2:55555/callback" })).status, 302);
      assert.equal((await authorize(run, challenge, { redirect_uri: "http://127.0.0.3:55555/callback" })).status, 400);
      for (const uri of [
        "http://x@127.0.0.2:55555/callback",
        "https://127.0.0.2:55555/callback",
        "http://127.0.0.2:55555/other",
        "http://127.0.0.2:55555/callback?x=1",
      ]) {
        const res = await authorize(run, challenge, { redirect_uri: uri });
        assert.equal(res.status, 400, uri);
        assert.equal(res.headers.get("location"), null, uri);
      }
    } finally {
      await setSettings(run, { redirect_uris: REDIRECT });
    }
  });
});

describe("a refresh keeps the time of the sign-in", () => {
  test("auth_time in both tokens is the sign-in time after a refresh and after a second one", async () => {
    const flow = await codeFlow(run);
    const signedIn = decode(flow.body.id_token).claims.auth_time;
    await new Promise((done) => setTimeout(done, 1100)); // auth_time counts whole seconds
    let token: string = flow.body.refresh_token;
    for (const round of ["first", "second"]) {
      const body: any = await (await tokenCall(run, { grant_type: "refresh_token", refresh_token: token }, basic("test-client", secretOf(run)))).json();
      assert.equal(decode(body.access_token).claims.auth_time, signedIn, `access token, ${round} refresh`);
      assert.equal(decode(body.id_token).claims.auth_time, signedIn, `ID token, ${round} refresh`);
      token = body.refresh_token;
    }
  });
});

describe("a token or code stands only for a user the run still has", () => {
  async function signedInThenUsers(users: string): Promise<{ own: Run; flow: Awaited<ReturnType<typeof codeFlow>>; redeem: () => Promise<Response>; refresh: () => Promise<Response> }> {
    const own = await openRun(m, "users");
    const flow = await codeFlow(own);
    const { verifier, challenge } = pkce();
    const code = await getCode(own, challenge);
    await setSettings(own, { users });
    const auth = basic("test-client", secretOf(own));
    return {
      own,
      flow,
      redeem: () => tokenCall(own, { grant_type: "authorization_code", code, redirect_uri: REDIRECT, code_verifier: verifier }, auth),
      refresh: () => tokenCall(own, { grant_type: "refresh_token", refresh_token: flow.body.refresh_token }, auth),
    };
  }

  async function invalidGrant(res: Response): Promise<void> {
    assert.equal(res.status, 400);
    assert.equal(((await res.json()) as any).error, "invalid_grant");
  }

  test("userinfo refuses a removed user with 401 invalid_token", async () => {
    const { own, flow } = await signedInThenUsers("carol");
    const res = await fetch(`${own.issuer}/userinfo`, { headers: { Authorization: `Bearer ${flow.body.access_token}` } });
    assert.equal(res.status, 401);
    assert.equal(((await res.json()) as any).error, "invalid_token");
  });

  test("a refresh token of a removed user is invalid_grant", async () => {
    await invalidGrant(await (await signedInThenUsers("carol")).refresh());
  });

  test("a code of a removed user is invalid_grant", async () => {
    await invalidGrant(await (await signedInThenUsers("carol")).redeem());
  });

  test("a user who stays in the list is still served", async () => {
    const { own, flow, redeem, refresh } = await signedInThenUsers("bob,alice");
    const info = await fetch(`${own.issuer}/userinfo`, { headers: { Authorization: `Bearer ${flow.body.access_token}` } });
    assert.equal(info.status, 200);
    assert.equal((await redeem()).status, 200);
    assert.equal((await refresh()).status, 200);
  });
});
