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
    { preferencesStatus: "loading" as const },
    { preferencesStatus: "saving" as const },
    { preferencesStatus: "error" as const, preferencesError: "disk error" },
    { permissionIssue: "unsupported" as const },
    { permissionIssue: "unavailable" as const },
  ].map((state) => sendBlocked({ ...ready, ...state }));
  expect(new Set([offline, ...reasons, ""]).size).toBe(reasons.length + 2);
  expect(
    sendBlocked({ ...ready, preferencesStatus: "error", preferencesError: "disk error" }),
  ).toContain("disk error");
});
