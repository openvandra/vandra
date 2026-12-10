import { describe, expect, it } from "vitest";
import { maxSecretLine, secretPage, secretProblem, secretsReady } from "./secretRequest.ts";

describe("secretProblem", () => {
  it("refuses what the Node would", () => {
    expect(secretProblem({ multiline: false }, "")).toBe("empty");
    expect(secretProblem({ multiline: false }, "a\nb")).toBe("lines");
    expect(secretProblem({ multiline: false }, "é".repeat(maxSecretLine / 2 + 1))).toBe("long");
    expect(secretProblem({ multiline: true }, "-----BEGIN-----\nkey\n-----END-----\n")).toBe(
      undefined,
    );
  });
});

describe("secretsReady", () => {
  const fields = [
    { name: "user", multiline: false },
    { name: "pass", multiline: false },
  ];
  it("waits for every field", () => {
    expect(secretsReady(fields, { user: "ada" })).toBe(false);
    expect(secretsReady(fields, { user: "ada", pass: "p" })).toBe(true);
    expect(secretsReady([], {})).toBe(false);
  });
});

describe("secretPage", () => {
  it("opens only plain web pages", () => {
    expect(secretPage("https://ci.example.com/tokens")).toEqual({
      href: "https://ci.example.com/tokens",
      host: "ci.example.com",
    });
    for (const bad of ["javascript:alert(1)", "file:///etc/passwd", "https://u:p@x.example", "x"])
      expect(secretPage(bad)).toBe(undefined);
  });
});
