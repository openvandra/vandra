import { expect, test } from "nsh/test";
import { withPasswordSocket } from "./password-socket.ts";

test("password socket scope restores the standard constructor and leaves relay and LAN alone", () => {
  const globals = globalThis as unknown as { WebSocket: typeof WebSocket };
  const original = globals.WebSocket;
  const opened: string[] = [];
  class StandardSocket {
    constructor(url: string) {
      opened.push(url);
    }
  }
  globals.WebSocket = StandardSocket as unknown as typeof WebSocket;
  try {
    withPasswordSocket("ws://127.0.0.1:17979/ws", () => {
      new WebSocket("wss://relay.example.test", "keywire.v1");
      new WebSocket("ws://192.0.2.1:17979/ws", "keywire.v1");
    });
    expect(opened).toEqual(["wss://relay.example.test", "ws://192.0.2.1:17979/ws"]);
    expect(globals.WebSocket === StandardSocket).toBe(true);
    try {
      withPasswordSocket("ws://127.0.0.1:17979/ws", () => {
        throw new Error("synthetic");
      });
    } catch {}
    expect(globals.WebSocket === StandardSocket).toBe(true);
  } finally {
    globals.WebSocket = original;
  }
});
