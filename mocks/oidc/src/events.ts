// The event bus: builds mocks.event/v1 envelopes and fans them out to stream subscribers.
import { randomBytes } from "node:crypto";
import * as manifest from "./manifest.js";

const ZERO_TRACE_ID = "0".repeat(32);
const TRACEPARENT = /^00-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$/;
const BACKLOG = 10000;

export type Payload = { redacted: true; digest: string; size: number } | { redacted: false; fields: Record<string, string> };

export interface Emit {
  correlation_id?: string;
  correlation_source?: "traceparent" | "generated";
  outcome?: "ok" | "fault" | "refused";
  fault?: string;
  latency_ms?: number;
  payload?: Payload;
}

export function newCorrelationId(): string {
  for (;;) {
    const id = randomBytes(16).toString("hex");
    if (id !== ZERO_TRACE_ID) return id;
  }
}

/** The correlation id of one call: the trace-id of a valid traceparent, else a fresh one. */
export function correlation(traceparent: string | undefined): { id: string; source: "traceparent" | "generated" } {
  const m = traceparent === undefined ? null : TRACEPARENT.exec(traceparent);
  if (m && m[1] !== ZERO_TRACE_ID) return { id: m[1] as string, source: "traceparent" };
  return { id: newCorrelationId(), source: "generated" };
}

/** A payload of safe fields only; a field the manifest does not declare safe is refused. */
export function clearPayload(fields: Record<string, string>): Payload {
  const unsafe = Object.keys(fields).filter((f) => !manifest.SAFE_FIELDS.includes(f));
  if (unsafe.length > 0) throw new Error(`fields ${unsafe.join(",")} are not declared safe in the manifest`);
  return { redacted: false, fields };
}

export function nowIso(): string {
  return new Date().toISOString();
}

export class Subscriber {
  readonly queue: string[] = [];
  wake: (() => void) | undefined;
  constructor(readonly runId: string | null) {}
  offer(line: string): void {
    if (this.queue.length >= BACKLOG) this.queue.shift(); // a subscriber that falls behind loses its oldest events
    this.queue.push(line);
    this.wake?.();
  }
}

export class EventBus {
  private readonly subscribers = new Set<Subscriber>();

  subscribe(runId: string | null): Subscriber {
    const sub = new Subscriber(runId);
    this.subscribers.add(sub);
    return sub;
  }

  unsubscribe(sub: Subscriber): void {
    this.subscribers.delete(sub);
  }

  emit(runId: string, kind: string, direction: "inbound" | "outbound" | "internal", summary: string, extra: Emit = {}): Record<string, unknown> {
    const event: Record<string, unknown> = {
      schema: "mocks.event/v1",
      event_id: "evt-" + randomBytes(12).toString("hex"),
      at: nowIso(),
      run_id: runId,
      correlation_id: extra.correlation_id ?? newCorrelationId(),
      correlation_source: extra.correlation_source ?? "generated",
      mock: { name: manifest.NAME, version: manifest.VERSION, contract: manifest.CONTRACT },
      kind,
      direction,
      protocol: "http",
      summary: summary.slice(0, 512) || "event",
    };
    if (extra.outcome) event.outcome = extra.outcome;
    if (extra.fault) event.fault = extra.fault;
    if (extra.latency_ms !== undefined) event.latency_ms = extra.latency_ms;
    if (extra.payload) event.payload = extra.payload;
    const line = JSON.stringify(event);
    for (const sub of this.subscribers) if (sub.runId === null || sub.runId === runId) sub.offer(line);
    return event;
  }
}
