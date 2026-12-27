import { expect, test } from "nsh/test";
import { TaskMessageChannel } from "./message-channel.ts";

const turn = () => new Promise<void>((resolve) => setTimeout(resolve, 10));

test("messages wait for microtasks, preserve order and start on onmessage", async () => {
  const channel = new TaskMessageChannel();
  const seen: unknown[] = [];
  channel.port2.postMessage(1);
  channel.port2.postMessage(2);
  channel.port1.onmessage = (event) => {
    seen.push(event.data);
  };
  await Promise.resolve();
  seen.push("microtask");
  await turn();
  expect(seen).toEqual(["microtask", 1, 2]);
  channel.port1.close();
  channel.port2.close();
});

test("listeners require start and close cancels pending delivery", async () => {
  const { port1, port2 } = new TaskMessageChannel();
  let received = 0;
  port1.addEventListener("message", () => {
    received++;
  });
  port2.postMessage(null);
  await turn();
  expect(received).toBe(0);
  port1.start();
  await turn();
  expect(received).toBe(1);
  port2.postMessage(null);
  port1.close();
  port2.postMessage(null);
  await turn();
  expect(received).toBe(1);
  port2.close();
});

test("pending delivery and payloads are bounded", () => {
  const { port1, port2 } = new TaskMessageChannel();
  expect(() => port2.postMessage({ secret: "synthetic" })).toThrow();
  expect(() => port2.postMessage("x".repeat(65537))).toThrow();
  expect(() => port2.postMessage(null, [port1])).toThrow();
  for (let i = 0; i < 128; i++) port2.postMessage(null);
  expect(() => port2.postMessage(null)).toThrow();
  port1.close();
  port2.close();
});
