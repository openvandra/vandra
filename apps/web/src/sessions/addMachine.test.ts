import { execFileSync } from "node:child_process";
import { describe, expect, it } from "vitest";
import { installCommand, joinLink, shellQuoted } from "./addMachine.ts";

describe("add a machine", () => {
  it("passes the link to the script as one word, whatever it holds", () => {
    const link = "https://example.test/#/networks/a'b;$(touch x)`id` c";
    const echoed = execFileSync("sh", ["-c", `printf %s ${shellQuoted(link)}`]).toString();
    expect(echoed).toBe(link);
    expect(installCommand("https://n.test/#/networks/k")).toBe(
      "curl -fsSL https://vandra.live/install.sh | sh -s -- 'https://n.test/#/networks/k'",
    );
  });

  it("joins by a link another machine reaches, never loopback", () => {
    expect(joinLink(["http://127.0.0.1:7878/#/networks/k"])).toBeUndefined();
    expect(joinLink(["http://127.0.0.1:7878/#/networks/k", "https://n.test/#/networks/k"])).toBe(
      "https://n.test/#/networks/k",
    );
  });
});
