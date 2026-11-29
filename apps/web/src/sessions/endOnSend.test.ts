import { describe, expect, it } from "vitest";
import { SentFollow } from "./endOnSend.ts";

describe("SentFollow", () => {
  it("leaves the reader where they are for messages that load or come from elsewhere", () => {
    const f = new SentFollow(undefined);
    expect(f.arrived("a")).toBe(false);
    // The last turn of the tail, come after the rest.
    expect(f.arrived("b")).toBe(false);
    expect(f.arrived("b")).toBe(false);
  });

  it("goes to the end once for the message this reader sent", () => {
    const f = new SentFollow("a");
    f.sent();
    expect(f.arrived("a")).toBe(false);
    expect(f.arrived("b")).toBe(true);
    expect(f.arrived("c")).toBe(false);
  });
});
