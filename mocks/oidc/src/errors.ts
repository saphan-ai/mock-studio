// Refusals of the control surface (spec section 5) and protocol errors of the listener (RFC 6749 section 5.2,
// OIDC Core 3.1.2.6). Each has one writer.

/** A refusal of a control request: the Refusal document of the spec, with its HTTP status. */
export class Refusal extends Error {
  constructor(
    readonly status: number,
    readonly reasonCode: string,
    message: string,
    readonly allowed?: unknown[],
  ) {
    super(message);
  }
  document(): Record<string, unknown> {
    const doc: Record<string, unknown> = { message: this.message, reason_code: this.reasonCode };
    if (this.allowed !== undefined) doc.allowed = this.allowed;
    return doc;
  }
}

/** What the listener sends back; written to the socket in one place. */
export interface Reply {
  status: number;
  headers: Record<string, string>;
  body: string;
  /** Set on a protocol error, so the event can record it as refused with its code. */
  error?: string;
}

export function jsonReply(status: number, doc: unknown, headers: Record<string, string> = {}): Reply {
  return {
    status,
    headers: { "Content-Type": "application/json", "Cache-Control": "no-store", Pragma: "no-cache", ...headers },
    body: JSON.stringify(doc),
  };
}

export interface ProtocolErrorSpec {
  status: number;
  error: string;
  description: string;
  /** When set, the error goes back to the client's redirect URI as query parameters (OIDC Core 3.1.2.6). */
  redirect?: { uri: string; state?: string };
  /** Adds a `WWW-Authenticate` challenge (invalid_client at the token endpoint; invalid_token and insufficient_scope at userinfo). */
  challenge?: string;
}

/** The one function that writes a protocol error. Every grant type and endpoint calls it. */
export function protocolError(spec: ProtocolErrorSpec): Reply {
  if (spec.redirect) {
    const target = new URL(spec.redirect.uri);
    target.searchParams.set("error", spec.error);
    target.searchParams.set("error_description", spec.description);
    if (spec.redirect.state !== undefined) target.searchParams.set("state", spec.redirect.state);
    return { status: 302, headers: { Location: target.toString(), "Cache-Control": "no-store" }, body: "", error: spec.error };
  }
  const headers: Record<string, string> = spec.challenge ? { "WWW-Authenticate": spec.challenge } : {};
  const reply = jsonReply(spec.status, { error: spec.error, error_description: spec.description }, headers);
  reply.error = spec.error;
  return reply;
}
