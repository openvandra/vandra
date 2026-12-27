// Only the synthetic Node probe imports this fault injector.
import { profileReceive } from "./client/profile.ts";

const NativeWebSocket = WebSocket;
const sockets = new Set<WebSocket>();
let unavailableUntil = 0;
let heldOffline = false;
let allowedOrigin = "";
let muted = false;
/** What is sent while muted is lost, with nobody told. */
export function muteFixtureSockets(on: boolean) {
  muted = on;
}
export function restrictFixtureSocketsTo(url: string) {
  allowedOrigin = new URL(url).origin;
}
class FixtureWebSocket extends NativeWebSocket {
  constructor(url: string | URL, protocols?: string | string[]) {
    if (allowedOrigin && new URL(String(url)).origin !== allowedOrigin)
      throw new Error("The relay fixture forbids direct sockets");
    if (heldOffline || Date.now() < unavailableUntil)
      throw new Error("Synthetic connection outage");
    if (sockets.size >= 16) throw new Error("Too many fixture sockets");
    super(url, protocols);
    sockets.add(this);
    this.addEventListener("message", profileReceive);
    this.addEventListener("close", () => sockets.delete(this), { once: true });
  }
  override send(data: Parameters<WebSocket["send"]>[0]) {
    if (!muted) super.send(data);
  }
}
(globalThis as unknown as { WebSocket: typeof WebSocket }).WebSocket = FixtureWebSocket;
export function interruptFixtureConnections() {
  unavailableUntil = Date.now() + 2000;
  for (const socket of sockets) socket.close();
}
export function holdFixtureOffline(on: boolean) {
  heldOffline = on;
  if (on) for (const socket of sockets) socket.close();
}
