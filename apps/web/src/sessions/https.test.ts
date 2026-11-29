import { describe, expect, it } from "vitest";
import { listenOf, portOf, validateHttps } from "./https.ts";

describe("portOf", () => {
  it.each([":7443", "0.0.0.0:7443", "[::]:7443", ""])("reads %j", (listen) => {
    expect(portOf(listen)).toBe("7443");
  });
  it("keeps a configured port", () => expect(portOf("[::]:8443")).toBe("8443"));
});

describe("listenOf", () => {
  it("listens on all interfaces", () => expect(listenOf("8443")).toBe(":8443"));
  it("sends a decimal port for number input notation", () => {
    expect(listenOf("1e3")).toBe(":1000");
    expect(listenOf("07443")).toBe(":7443");
  });
});

const form = { port: "7443", certFile: "/certs/example.crt", keyFile: "/certs/example.key" };

describe("validateHttps", () => {
  it.each(["1", "7443", "65535", "1e3"])("accepts port %s and absolute paths", (port) => {
    expect(validateHttps({ ...form, port })).toEqual({});
  });
  it.each(["", " ", "0", "-1", "65536", "7443.5", "NaN", "Infinity", "abc"])(
    "rejects port %j",
    (port) => {
      expect(validateHttps({ ...form, port })).toEqual({ port: "https.invalidPort" });
    },
  );
  it.each(["", " ", "certs/example.pem", "~/example.pem"])("rejects path %j", (path) => {
    expect(validateHttps({ ...form, certFile: path, keyFile: path })).toEqual({
      certFile: "https.invalidPath",
      keyFile: "https.invalidPath",
    });
  });
  it("reports each invalid field independently", () => {
    expect(validateHttps({ ...form, certFile: "" })).toEqual({ certFile: "https.invalidPath" });
    expect(validateHttps({ ...form, keyFile: "", port: "0" })).toEqual({
      port: "https.invalidPort",
      keyFile: "https.invalidPath",
    });
  });
});
