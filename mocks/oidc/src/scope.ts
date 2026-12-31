// One run's scope: its settings, its test clients and users, its codes and refresh tokens. Two scopes share nothing.
import type { EventBus, Emit } from "./events.js";
import { Refusal } from "./errors.js";
import * as manifest from "./manifest.js";
import { randomToken, sha256 } from "./crypto.js";

export type SettingValue = string | number | boolean;

const NAME_PATTERN = /^[a-z0-9][a-z0-9._-]{1,31}$/;

export interface Client {
  secret: string; // handed out by the control surface only
  digest: Buffer; // what the token endpoint compares against
}

export interface CodeGrant {
  clientId: string;
  user: string;
  redirectUri: string;
  challenge: string;
  scope: string;
  nonce: string | undefined;
  authTime: number;
}

export interface RefreshGrant {
  clientId: string;
  user: string;
  scope: string;
  expiresAt: number;
  /** When the user signed in; a refresh keeps it (OpenID Connect Core 12.2). */
  authTime: number;
}

function declared(): Map<string, manifest.SettingDef> {
  return new Map(manifest.settings().map((s) => [s.name, s]));
}

function typeOk(def: manifest.SettingDef, value: unknown): boolean {
  if (def.type === "boolean") return typeof value === "boolean";
  if (def.type === "integer") return typeof value === "number" && Number.isInteger(value);
  return typeof value === "string";
}

function names(list: string): string[] {
  return list === "" ? [] : list.split(",").map((n) => n.trim());
}

/** Why a list of names is not acceptable, or undefined when it is. `required` demands at least one. */
function nameListProblem(value: string, required: boolean): string | undefined {
  const list = names(value);
  if (required && list.length === 0) return "takes 1 to 8 names";
  if (list.length > manifest.MAX_NAMES) return "takes 1 to 8 names";
  if (!list.every((n) => NAME_PATTERN.test(n))) return "takes names of 2 to 32 lower-case letters, digits, dot, underscore or hyphen";
  return undefined;
}

function uriListProblem(value: string): string | undefined {
  const list = names(value);
  if (list.length === 0 || list.length > manifest.MAX_NAMES) return "takes 1 to 8 absolute redirect URIs";
  for (const uri of list) {
    try {
      const u = new URL(uri);
      if (!/^https?:$/.test(u.protocol) || u.hash !== "") return "takes http or https URIs with no fragment";
    } catch {
      return "takes 1 to 8 absolute redirect URIs";
    }
  }
  return undefined;
}

/** Check a whole settings request; throw the first refusal and apply nothing. */
export function validateSettings(request: unknown): Record<string, SettingValue> {
  const defs = declared();
  if (request === null || typeof request !== "object" || Array.isArray(request)) {
    throw new Refusal(400, "request-invalid", "The settings request body is not a JSON object, so nothing was applied; send an object of setting name to value.");
  }
  const entries = Object.entries(request as Record<string, unknown>);
  for (const [name] of entries) {
    if (!defs.has(name)) {
      throw new Refusal(422, "setting-unknown", `The setting "${name}" is not declared by this mock and the whole request was refused; use one of the allowed settings.`, [...defs.keys()].sort());
    }
  }
  const clean: Record<string, SettingValue> = {};
  for (const [name, value] of entries) {
    const def = defs.get(name) as manifest.SettingDef;
    if (!typeOk(def, value)) {
      throw new Refusal(422, "setting-type-invalid", `The setting "${name}" takes a ${def.type} and the whole request was refused; send a value of that type.`);
    }
    const out = (what: string): Refusal => new Refusal(422, "setting-out-of-range", `The setting "${name}" ${what} and the whole request was refused; send an acceptable value.`);
    if (typeof value === "number") {
      if ((def.minimum !== undefined && value < def.minimum) || (def.maximum !== undefined && value > def.maximum)) {
        throw out(`takes a value from ${def.minimum} to ${def.maximum}`);
      }
      if (name === "error_status" && value !== 0 && value < manifest.ERROR_STATUS_MIN) throw out("takes 0 or a status from 400 to 599");
    }
    if (typeof value === "string") {
      const problem = name === "redirect_uris" ? uriListProblem(value) : name === "clients" || name === "users" ? nameListProblem(value, true) : name === "revoked_clients" ? nameListProblem(value, false) : undefined;
      if (problem) throw out(problem);
    }
    clean[name] = value as SettingValue;
  }
  return clean;
}

export class Scope {
  settings: Record<string, SettingValue> = {};
  clients = new Map<string, Client>();
  readonly codes = new Map<string, CodeGrant>();
  readonly refreshTokens = new Map<string, RefreshGrant>();
  /** Codes already redeemed, each mapped to the refresh token it produced; a code shown twice withdraws that token. */
  readonly usedCodes = new Map<string, string | undefined>();
  readonly closing = new AbortController();
  /** The listener's calls that are still being served; closing the run waits for them. */
  readonly calls = new Set<Promise<void>>();
  /** Made fresh for each scope and at each reset; an access token carries it and userinfo takes no other. */
  tokenBinding = randomToken(12);

  constructor(
    readonly runId: string,
    readonly host: string,
    public port: number,
    private readonly bus: EventBus,
  ) {
    this.resetSettings();
  }

  get issuer(): string {
    const host = this.host.includes(":") ? `[${this.host}]` : this.host;
    return `http://${host}:${this.port}`;
  }

  str(name: string): string {
    return String(this.settings[name]);
  }
  num(name: string): number {
    return Number(this.settings[name]);
  }
  bool(name: string): boolean {
    return this.settings[name] === true;
  }

  userNames(): string[] {
    return names(this.str("users"));
  }
  /** Whether the run still has this user; a token or code stands for no other. */
  hasUser(user: string): boolean {
    return this.userNames().includes(user);
  }
  redirectUris(): string[] {
    return names(this.str("redirect_uris"));
  }
  isRevoked(clientId: string): boolean {
    return names(this.str("revoked_clients")).includes(clientId);
  }

  private makeClients(): void {
    this.clients = new Map();
    for (const name of names(this.str("clients"))) {
      const secret = randomToken();
      this.clients.set(name, { secret, digest: sha256(secret) });
    }
  }

  resetSettings(): void {
    this.settings = Object.fromEntries(manifest.settings().map((s) => [s.name, s.default]));
    this.makeClients();
  }

  apply(clean: Record<string, SettingValue>): Record<string, SettingValue> {
    Object.assign(this.settings, clean);
    if ("clients" in clean) this.makeClients();
    this.emit("scenario.set", "internal", "settings set: " + Object.keys(clean).sort().join(", ")); // names only
    return { ...this.settings };
  }

  reset(): void {
    this.resetSettings();
    this.codes.clear();
    this.usedCodes.clear();
    this.refreshTokens.clear();
    this.tokenBinding = randomToken(12);
    this.emit("scope.reset", "internal", "per-run settings returned to their defaults");
  }

  /** What the control surface hands out: each client's id and its secret for this run. */
  clientSnapshot(): Record<string, { client_id: string; client_secret: string }> {
    return Object.fromEntries([...this.clients].map(([id, c]) => [id, { client_id: id, client_secret: c.secret }]));
  }

  emit(kind: string, direction: "inbound" | "outbound" | "internal", summary: string, extra: Emit = {}): void {
    this.bus.emit(this.runId, kind, direction, summary, extra);
  }
}
