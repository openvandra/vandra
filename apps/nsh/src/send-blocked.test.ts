import { expect, test } from "nsh/test";
import { sendBlocked } from "./send-blocked.ts";

const ready = { connected: true, disabled: false, work: "" as const, ownBlocked: false };

test("only a lost connection reads as one", () => {
  expect(sendBlocked(ready)).toBe("");
  const offline = sendBlocked({ ...ready, connected: false, disabled: true, work: "sending" });
  const reasons = [
    { disabled: true },
    { work: "sending" as const },
    { work: "checking" as const, creation: "uncertain" as const },
    { work: "attaching" as const },
    { creation: "uncertain" as const },
    { ownBlocked: true },
  ].map((state) => sendBlocked({ ...ready, ...state }));
  expect(new Set([offline, ...reasons, ""]).size).toBe(reasons.length + 2);
});
