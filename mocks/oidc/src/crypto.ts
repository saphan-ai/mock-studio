// Everything that signs, verifies or compares a secret. node:crypto only; no JWT library.
import { createHash, createPublicKey, createSign, createVerify, generateKeyPairSync, randomBytes, timingSafeEqual } from "node:crypto";
import type { JsonWebKey, KeyObject } from "node:crypto";

const SECRET_BYTES = 32;

export function b64url(data: Buffer | string): string {
  return Buffer.from(data).toString("base64url");
}

export function randomToken(bytes = SECRET_BYTES): string {
  return randomBytes(bytes).toString("base64url");
}

/** The signing key: made in memory when the mock starts, never written anywhere. */
export class SigningKey {
  readonly kid: string;
  readonly jwk: JsonWebKey & { kid: string; use: string; alg: string };
  private readonly privateKey: KeyObject;
  private readonly publicKey: KeyObject;

  constructor() {
    const pair = generateKeyPairSync("rsa", { modulusLength: 2048 });
    this.privateKey = pair.privateKey;
    this.publicKey = pair.publicKey;
    const pub = pair.publicKey.export({ format: "jwk" });
    // The key id is the RFC 7638 thumbprint of the public key.
    this.kid = b64url(createHash("sha256").update(JSON.stringify({ e: pub.e, kty: pub.kty, n: pub.n })).digest());
    this.jwk = { ...pub, kid: this.kid, use: "sig", alg: "RS256" };
  }

  /** The one function that signs: a compact JWS (RS256) over the claims. */
  signJwt(claims: Record<string, unknown>): string {
    const head = b64url(JSON.stringify({ alg: "RS256", typ: "JWT", kid: this.kid }));
    const body = b64url(JSON.stringify(claims));
    const sig = createSign("RSA-SHA256").update(`${head}.${body}`).sign(this.privateKey);
    return `${head}.${body}.${b64url(sig)}`;
  }

  /** The claims of a token this key signed, or undefined when the signature, the form or the algorithm is wrong. */
  verifyJwt(token: string): Record<string, unknown> | undefined {
    const parts = token.split(".");
    if (parts.length !== 3) return undefined;
    const [head, body, sig] = parts as [string, string, string];
    try {
      const header = JSON.parse(Buffer.from(head, "base64url").toString("utf8")) as { alg?: string; kid?: string };
      if (header.alg !== "RS256" || header.kid !== this.kid) return undefined;
      const ok = createVerify("RSA-SHA256").update(`${head}.${body}`).verify(this.publicKey, Buffer.from(sig, "base64url"));
      return ok ? (JSON.parse(Buffer.from(body, "base64url").toString("utf8")) as Record<string, unknown>) : undefined;
    } catch {
      return undefined;
    }
  }
}

/** Verify a token against a published JWK, the way a relying party does. Used by tests and by the skill's example. */
export function verifyWithJwk(token: string, jwk: JsonWebKey): Record<string, unknown> | undefined {
  const [head, body, sig] = token.split(".");
  if (head === undefined || body === undefined || sig === undefined) return undefined;
  const ok = createVerify("RSA-SHA256")
    .update(`${head}.${body}`)
    .verify(createPublicKey({ key: jwk, format: "jwk" }), Buffer.from(sig, "base64url"));
  return ok ? (JSON.parse(Buffer.from(body, "base64url").toString("utf8")) as Record<string, unknown>) : undefined;
}

export function sha256(value: string): Buffer {
  return createHash("sha256").update(value).digest();
}

/** Two strings equal, compared as SHA-256 digests in constant time. */
export function sameSecret(a: string, b: Buffer): boolean {
  return timingSafeEqual(sha256(a), b);
}

/** The S256 transform of a PKCE verifier (RFC 7636 section 4.2). */
export function s256(verifier: string): string {
  return b64url(sha256(verifier));
}

/** Whether the verifier hashes to the stored challenge. */
export function pkceMatches(verifier: string, challenge: string): boolean {
  return timingSafeEqual(sha256(s256(verifier)), sha256(challenge));
}

/** The left half of the SHA-256 of an access token, base64url: the at_hash of an ID token (OIDC Core 3.1.3.6). */
export function atHash(accessToken: string): string {
  return b64url(sha256(accessToken).subarray(0, 16));
}
