// The provider itself: discovery, JWKS, authorize, token and userinfo. Each handler returns a Reply; the listener
// records events around it and writes it. Three functions are the only ones of their kind here: `issue` signs,
// `authenticateClient` authenticates a client, and `protocolError` (errors.ts) writes an error. Every grant calls them.
import { pkceMatches, atHash, randomToken, sameSecret } from "./crypto.js";
import type { SigningKey } from "./crypto.js";
import { jsonReply, protocolError } from "./errors.js";
import type { Reply } from "./errors.js";
import { isLoopback } from "./loopback.js";
import type { Scope } from "./scope.js";

/** Lifetime of a token that is not issued expired, in seconds. */
const TOKEN_TTL_S = 3600;
const REFRESH_TTL_S = 86400;
const CODE_VERIFIER = /^[A-Za-z0-9._~-]{43,128}$/;
const CODE_CHALLENGE = /^[A-Za-z0-9_-]{43}$/;
const SCOPES = ["openid", "profile", "email", "offline_access"];
/** The `token_use` claim of an access token. An ID token never carries it, so it cannot pass for one. */
const ACCESS_USE = "access";

export interface Call {
  method: string;
  path: string;
  query: URLSearchParams;
  form: URLSearchParams;
  authorization: string | undefined;
}

export interface Ctx {
  scope: Scope;
  key: SigningKey;
  /** Record that a setting changed this answer. */
  fault(setting: string, summary: string): void;
  /** Resolves after `ms`, or at once when the scope closes. */
  sleep(ms: number): Promise<void>;
}

const now = (): number => Math.floor(Date.now() / 1000);

export async function handle(ctx: Ctx, call: Call): Promise<Reply> {
  const { path, method } = call;
  if (path === "/.well-known/openid-configuration") return only(method, ["GET"], () => discovery(ctx.scope));
  if (path === "/jwks.json") return only(method, ["GET"], () => jsonReply(200, { keys: [ctx.key.jwk] }));
  if (path === "/authorize") return only(method, ["GET"], () => authorize(ctx.scope, call));
  if (path === "/token") {
    return method === "POST" ? token(ctx, call) : notAllowed(method, ["POST"]);
  }
  if (path === "/userinfo") return only(method, ["GET", "POST"], () => userinfo(ctx, call));
  return protocolError({ status: 404, error: "invalid_request", description: `The path ${path} is not an endpoint of this provider and nothing was done; see the discovery document for the endpoints.` });
}

function notAllowed(method: string, allowed: string[]): Reply {
  return protocolError({ status: 405, error: "invalid_request", description: `${method} is not allowed on this endpoint and nothing was done; use ${allowed.join(" or ")}.` });
}

function only(method: string, allowed: string[], run: () => Reply): Reply {
  return allowed.includes(method) ? run() : notAllowed(method, allowed);
}

function discovery(scope: Scope): Reply {
  const i = scope.issuer;
  return jsonReply(200, {
    issuer: i,
    authorization_endpoint: `${i}/authorize`,
    token_endpoint: `${i}/token`,
    userinfo_endpoint: `${i}/userinfo`,
    jwks_uri: `${i}/jwks.json`,
    response_types_supported: ["code"],
    response_modes_supported: ["query"],
    grant_types_supported: ["authorization_code", "client_credentials", "refresh_token"],
    subject_types_supported: ["public"],
    id_token_signing_alg_values_supported: ["RS256"],
    scopes_supported: SCOPES,
    token_endpoint_auth_methods_supported: ["client_secret_basic", "client_secret_post"],
    code_challenge_methods_supported: ["S256"],
    claims_supported: ["sub", "iss", "aud", "exp", "iat", "auth_time", "nonce", "at_hash", "name", "preferred_username", "email"],
    authorization_response_iss_parameter_supported: true,
  });
}

/** A redirect URI matches a registered one exactly, except that a loopback address may use another port (RFC 8252 7.3). */
function redirectAllowed(scope: Scope, uri: string): boolean {
  let given: URL;
  try {
    given = new URL(uri);
  } catch {
    return false;
  }
  if (given.hash !== "") return false;
  return scope.redirectUris().some((registered) => {
    if (registered === uri) return true;
    const r = new URL(registered);
    return isLoopback(r.hostname) && r.username === given.username && r.password === given.password && r.hostname === given.hostname && r.protocol === given.protocol && r.pathname === given.pathname && r.search === given.search;
  });
}

function authorize(scope: Scope, call: Call): Reply {
  const q = call.query;
  const clientId = q.get("client_id") ?? "";
  const redirectUri = q.get("redirect_uri") ?? "";
  // Until the client and the redirect URI are known good, the error is shown here and never redirected (RFC 6749 4.1.2.1).
  if (!scope.clients.has(clientId)) {
    return protocolError({ status: 400, error: "invalid_request", description: "The client_id is not a client of this run and the request was refused; use a client the control surface lists." });
  }
  if (!redirectAllowed(scope, redirectUri)) {
    return protocolError({ status: 400, error: "invalid_request", description: "The redirect_uri is missing or is not registered and the request was refused; set it to one of the redirect_uris of the run." });
  }
  const state = q.get("state") ?? undefined;
  const back = (error: string, description: string): Reply =>
    protocolError({ status: 302, error, description, redirect: { uri: redirectUri, ...(state !== undefined ? { state } : {}) } });

  if (q.get("response_type") !== "code") return back("unsupported_response_type", "Only response_type=code is served; the request was refused.");
  const challenge = q.get("code_challenge");
  if (challenge === null) return back("invalid_request", "The code_challenge is missing and the request was refused; PKCE is required.");
  if (q.get("code_challenge_method") !== "S256") return back("invalid_request", "Only code_challenge_method=S256 is served, plain is refused; send S256.");
  if (!CODE_CHALLENGE.test(challenge)) return back("invalid_request", "The code_challenge is not the base64url of a SHA-256 digest and the request was refused; send an S256 challenge.");
  const wanted = q.get("login_hint");
  const users = scope.userNames();
  const user = wanted === null ? (users[0] as string) : users.find((u) => u === wanted);
  if (user === undefined) return back("access_denied", "The login_hint names no user of this run and the request was refused; use one the users setting lists.");

  const code = randomToken();
  scope.codes.set(code, {
    clientId, user, redirectUri, challenge,
    scope: q.get("scope") ?? "",
    nonce: q.get("nonce") ?? undefined,
    authTime: now(),
  });
  const target = new URL(redirectUri);
  target.searchParams.set("code", code);
  if (state !== undefined) target.searchParams.set("state", state);
  target.searchParams.set("iss", scope.issuer);
  return { status: 302, headers: { Location: target.toString(), "Cache-Control": "no-store" }, body: "" };
}

/** The one function that authenticates a client: client_secret_basic or client_secret_post. Returns the client id or the error. */
export function authenticateClient(scope: Scope, call: Call): { clientId: string } | { error: Reply } {
  let id = call.form.get("client_id") ?? "";
  let secret = call.form.get("client_secret") ?? "";
  if (call.authorization?.toLowerCase().startsWith("basic ")) {
    const decoded = Buffer.from(call.authorization.slice(6).trim(), "base64").toString("utf8");
    const at = decoded.indexOf(":");
    const part = (s: string): string => {
      try {
        return decodeURIComponent(s.replace(/\+/g, " "));
      } catch {
        return s;
      }
    };
    id = at < 0 ? "" : part(decoded.slice(0, at));
    secret = at < 0 ? "" : part(decoded.slice(at + 1));
  }
  const client = scope.clients.get(id);
  // An unknown client is compared against a throwaway so the time taken does not tell it from a wrong secret.
  const good = sameSecret(secret, client?.digest ?? Buffer.alloc(32, 1)) && client !== undefined && !scope.isRevoked(id);
  if (!good) {
    return { error: protocolError({ status: 401, error: "invalid_client", description: "Client authentication failed: the client is unknown, revoked or the secret is wrong; use the id and secret the control surface lists.", challenge: 'Basic realm="oidc-mock"' }) };
  }
  return { clientId: id };
}

interface Issued {
  user: string | undefined;
  clientId: string;
  scope: string;
  nonce?: string | undefined;
  authTime?: number;
  withRefresh: boolean;
  /** The refresh token this one replaces; it stops working once the new one exists. */
  replaces?: string;
}

/** The one function that issues tokens: it signs every access and ID token and mints the refresh token. */
export function issue(ctx: Ctx, grant: Issued): Reply & { refresh?: string } {
  const { scope, key } = ctx;
  const expired = scope.bool("token_expired");
  const iat = expired ? now() - TOKEN_TTL_S - 1 : now();
  const exp = expired ? now() - 1 : iat + TOKEN_TTL_S;
  const sub = grant.user ?? grant.clientId;
  // `auth_time` is there only when a user signed in: a client's own token stands for no user, whatever its `sub`.
  const signedIn = grant.user === undefined ? {} : { auth_time: grant.authTime ?? iat };
  const access = key.signJwt({ iss: scope.issuer, sub, aud: grant.clientId, client_id: grant.clientId, scope: grant.scope, iat, exp, jti: randomToken(12), token_use: ACCESS_USE, run_binding: scope.tokenBinding, ...signedIn });
  const body: Record<string, unknown> = { access_token: access, token_type: "Bearer", expires_in: Math.max(0, exp - now()), scope: grant.scope };
  if (grant.user !== undefined && grant.scope.split(" ").includes("openid")) {
    const claims: Record<string, unknown> = { iss: scope.issuer, sub, aud: grant.clientId, iat, exp, auth_time: grant.authTime ?? iat, at_hash: atHash(access) };
    if (grant.nonce !== undefined) claims.nonce = grant.nonce;
    body.id_token = key.signJwt(claims);
  }
  let refresh: string | undefined;
  if (grant.withRefresh && grant.user !== undefined) {
    refresh = randomToken();
    scope.refreshTokens.set(refresh, { clientId: grant.clientId, user: grant.user, scope: grant.scope, expiresAt: expired ? now() - 1 : now() + REFRESH_TTL_S, authTime: grant.authTime ?? iat });
    body.refresh_token = refresh;
  }
  const reply = jsonReply(200, body) as Reply & { refresh?: string };
  if (refresh !== undefined) reply.refresh = refresh;
  return reply;
}

async function token(ctx: Ctx, call: Call): Promise<Reply> {
  const { scope } = ctx;
  const delay = scope.num("token_delay_ms");
  if (delay > 0) {
    ctx.fault("token_delay_ms", `holding the token answer for ${delay} ms`);
    await ctx.sleep(delay);
  }
  const auth = authenticateClient(scope, call);
  if ("error" in auth) return auth.error;
  const clientId = auth.clientId;
  const bad = (description: string): Reply => protocolError({ status: 400, error: "invalid_grant", description });

  switch (call.form.get("grant_type")) {
    case "client_credentials":
      return issue(ctx, { user: undefined, clientId, scope: call.form.get("scope") ?? "", withRefresh: false });

    case "authorization_code": {
      const code = call.form.get("code") ?? "";
      const grant = scope.codes.get(code);
      scope.codes.delete(code); // a code works once, whatever happens next
      if (grant === undefined) {
        const earlier = scope.usedCodes.get(code);
        if (earlier !== undefined) scope.refreshTokens.delete(earlier); // a reused code withdraws what it produced (RFC 6749 4.1.2)
        return bad("The authorization code is unknown or was already used; start the flow again.");
      }
      scope.usedCodes.set(code, undefined);
      if (grant.clientId !== clientId) return bad("The authorization code was issued to another client; start the flow again.");
      if (grant.redirectUri !== (call.form.get("redirect_uri") ?? "")) return bad("The redirect_uri differs from the one the code was issued for; send the same one.");
      const verifier = call.form.get("code_verifier") ?? "";
      if (!CODE_VERIFIER.test(verifier) || !pkceMatches(verifier, grant.challenge)) {
        return bad("The code_verifier is missing or does not match the code_challenge; send the verifier the challenge was made from.");
      }
      if (!scope.hasUser(grant.user)) return bad("The user of the authorization code is no longer a user of this run; start the flow again.");
      const reply = issue(ctx, { user: grant.user, clientId, scope: grant.scope, nonce: grant.nonce, authTime: grant.authTime, withRefresh: true });
      scope.usedCodes.set(code, reply.refresh);
      delete reply.refresh;
      return reply;
    }

    case "refresh_token": {
      const old = call.form.get("refresh_token") ?? "";
      const grant = scope.refreshTokens.get(old);
      if (grant === undefined || grant.clientId !== clientId || grant.expiresAt <= now()) {
        scope.refreshTokens.delete(old);
        return bad("The refresh token is unknown, expired or was issued to another client; sign in again.");
      }
      if (!scope.hasUser(grant.user)) {
        scope.refreshTokens.delete(old);
        return bad("The user of the refresh token is no longer a user of this run; sign in again.");
      }
      let granted = grant.scope;
      const asked = call.form.get("scope");
      if (asked !== null) {
        const have = grant.scope.split(" ");
        if (!asked.split(" ").every((s) => have.includes(s))) {
          return protocolError({ status: 400, error: "invalid_scope", description: "The scope asks for more than the refresh token was granted; ask for the same or less." });
        }
        granted = asked;
      }
      scope.refreshTokens.delete(old); // rotation: the old token stops working
      const reply = issue(ctx, { user: grant.user, clientId, scope: granted, authTime: grant.authTime, withRefresh: true });
      delete reply.refresh;
      return reply;
    }

    case null:
      return protocolError({ status: 400, error: "invalid_request", description: "The grant_type is missing and the request was refused; send authorization_code, client_credentials or refresh_token." });
    default:
      return protocolError({ status: 400, error: "unsupported_grant_type", description: "That grant_type is not served and the request was refused; use authorization_code, client_credentials or refresh_token." });
  }
}

function userinfo(ctx: Ctx, call: Call): Reply {
  const { scope, key } = ctx;
  const fail = (description: string): Reply =>
    protocolError({ status: 401, error: "invalid_token", description, challenge: 'Bearer error="invalid_token"' });
  if (!call.authorization?.toLowerCase().startsWith("bearer ")) return fail("No bearer access token was sent and the request was refused; send Authorization: Bearer <access_token>.");
  const claims = key.verifyJwt(call.authorization.slice(7).trim());
  const foreign = "The access token is not one this run issued and the request was refused; send a token from this run's token endpoint.";
  if (claims === undefined || claims.iss !== scope.issuer) return fail(foreign);
  if (claims.token_use !== ACCESS_USE) return fail("The bearer token is not an access token and the request was refused; send the access_token, not the id_token.");
  // The issuer is only host and port, which a later run may get again.
  if (claims.run_binding !== scope.tokenBinding) return fail(foreign);
  if (typeof claims.exp !== "number" || claims.exp <= now()) return fail("The access token has expired and the request was refused; get a new one.");
  const granted = String(claims.scope ?? "").split(" ");
  if (!granted.includes("openid")) {
    return protocolError({ status: 403, error: "insufficient_scope", description: "The access token lacks the openid scope and the request was refused; sign in asking for openid.", challenge: 'Bearer error="insufficient_scope", scope="openid"' });
  }
  if (typeof claims.auth_time !== "number") return fail("The access token stands for no signed-in user and the request was refused; get one by signing a user in.");
  const sub = String(claims.sub);
  if (!scope.hasUser(sub)) return fail("The user of the access token is no longer a user of this run and the request was refused; sign in again.");
  const out: Record<string, unknown> = { sub };
  if (granted.includes("profile")) Object.assign(out, { name: sub, preferred_username: sub });
  if (granted.includes("email")) Object.assign(out, { email: `${sub}@acme-example.test`, email_verified: false });
  return jsonReply(200, out);
}
