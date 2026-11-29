import { describe, expect, it } from "vitest";
import { machineOS } from "./machineOS.ts";

describe("machineOS", () => {
  it("names the system with its version, a distribution by its own name", () => {
    expect(machineOS("macos", "26.1")).toBe("macOS 26.1");
    expect(machineOS("linux", "Ubuntu 24.04.1 LTS")).toBe("Ubuntu 24.04.1 LTS");
    expect(machineOS("windows")).toBe("Windows");
    expect(machineOS(undefined, "26.1")).toBeUndefined();
  });
});
