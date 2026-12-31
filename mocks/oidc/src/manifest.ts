// The mock's manifest (mocks.adapter/v1) and its declared settings. Built here, in one place;
// mocks.manifest.json beside the package is its rendering (`node dist/src/main.js manifest`) and a test keeps the two equal.

export const CONTRACT = "mocks.adapter/v1";
export const NAME = "oidc-mock";
export const VERSION = "0.1.0";
export const DEFAULT_CONTROL_URL = "http://127.0.0.1:19100";

export const SAFE_FIELDS = ["method", "path", "grant_type", "client_id", "scope"];

export const DELAY_MAX_MS = 10000;
export const MAX_NAMES = 8;
/** Largest status `error_status` may force; 1 to 399 are refused (a status below 400 is not an error). */
export const ERROR_STATUS_MIN = 400;
export const ERROR_STATUS_MAX = 599;

export type SettingType = "string" | "integer" | "boolean";
export interface SettingDef {
  name: string;
  description: string;
  type: SettingType;
  default: string | number | boolean;
  minimum?: number;
  maximum?: number;
  scope: "run";
  effect?: { protocol: "http"; value: string | number | boolean; expect: { http_status: number } };
}

export const DEFAULT_CLIENTS = "test-client";
export const DEFAULT_USERS = "alice";
export const DEFAULT_REDIRECT_URIS = "http://127.0.0.1:8080/callback";

export function settings(): SettingDef[] {
  return [
    {
      name: "token_expired",
      description: "When true, every token the mock issues (access, ID and refresh) is issued already expired.",
      type: "boolean",
      default: false,
      scope: "run",
    },
    {
      name: "revoked_clients",
      description: "Comma-separated client names refused invalid_client at the token endpoint, as a revoked client is; empty revokes none.",
      type: "string",
      default: "",
      scope: "run",
    },
    {
      name: "token_delay_ms",
      description: "Milliseconds the token endpoint waits before it answers; 0 turns it off.",
      type: "integer",
      default: 0,
      minimum: 0,
      maximum: DELAY_MAX_MS,
      scope: "run",
    },
    {
      name: "clients",
      description:
        "Comma-separated names of the test clients this run knows, 1 to 8 names of lower-case letters, digits, dot, underscore or hyphen. Each gets a new secret, shown only by the control surface, whenever the setting is set. The secrets are never in this file.",
      type: "string",
      default: DEFAULT_CLIENTS,
      scope: "run",
    },
    {
      name: "users",
      description:
        "Comma-separated names of the test users, 1 to 8 names as for clients. The authorize endpoint signs in the user named by login_hint, else the first.",
      type: "string",
      default: DEFAULT_USERS,
      scope: "run",
    },
    {
      name: "redirect_uris",
      description:
        "Comma-separated redirect URIs every client may use. An exact match is required, except that the port of a loopback address may differ (RFC 8252 section 7.3).",
      type: "string",
      default: DEFAULT_REDIRECT_URIS,
      scope: "run",
    },
    {
      name: "error_status",
      description: "HTTP status every request to the run's listener is answered with instead of its normal result; 0 turns it off. Values 1 to 399 are refused.",
      type: "integer",
      default: 0,
      minimum: 0,
      maximum: ERROR_STATUS_MAX,
      scope: "run",
      effect: { protocol: "http", value: 503, expect: { http_status: 503 } },
    },
  ];
}

export function build(controlUrl: string = DEFAULT_CONTROL_URL): Record<string, unknown> {
  return {
    contract: CONTRACT,
    name: NAME,
    version: VERSION,
    description:
      "An OpenID Connect and OAuth 2.0 provider: authorization code with PKCE, client credentials, refresh, discovery, JWKS and userinfo, with signed tokens and per-run client secrets.",
    protocols: ["http"],
    control: { url: controlUrl },
    settings: settings(),
    safe_fields: SAFE_FIELDS,
    conformance: { probe: { http: { method: "GET", path: "/.well-known/openid-configuration" } } },
  };
}
