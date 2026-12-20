import { expect, it } from "vitest";
import { asksBeforeFraming } from "./deviceAddress.ts";

it("asks before framing an address that names the device opening it", () => {
  for (const host of [
    "127.0.0.1:8090",
    "127.1",
    "2130706433",
    "0x7f.1",
    "127.42.1.2",
    "localhost",
    "LOCALHOST.",
    "app.localhost",
    "[::1]",
    "[0:0:0:0:0:0:0:1]",
    "0.0.0.0:8090",
    "0",
    "[::]",
    "[::ffff:127.0.0.1]",
    "[::ffff:0.0.0.0]",
  ]) {
    expect(asksBeforeFraming(`http://${host}/`, false), host).toBe(true);
  }
});

it("frames other addresses, and any on the Node's own machine, at once", () => {
  for (const address of [
    "https://localhost.example/",
    "https://localhost@example.test/127.0.0.1",
    "http://192.0.2.10:8090/",
    "http://[::ffff:192.0.2.10]/",
    "http://[::ffff:128.0.0.1]/",
    "http://[2001:db8::7f00:1]/",
    "file:///tmp/index.html",
    "not a url",
  ]) {
    expect(asksBeforeFraming(address, false), address).toBe(false);
  }
  expect(asksBeforeFraming("http://127.0.0.1:8090/", true)).toBe(false);
});
