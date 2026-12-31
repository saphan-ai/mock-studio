// The one answer to "is this host loopback": the control surface, a run's listener and a redirect URI all ask here.
import net from "node:net";

/** Whether a host, bracketed or bare when IPv6, is a loopback address (127.0.0.0/8, ::1, localhost). */
export function isLoopback(host: string): boolean {
  const bare = host.replace(/^\[|\]$/g, "");
  return bare === "localhost" || bare === "::1" || (net.isIPv4(bare) && bare.startsWith("127."));
}
