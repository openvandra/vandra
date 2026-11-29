import { expect, it } from "vitest";
import { findHere, type LocalAccess, localAccess } from "./localAccess.ts";

it("asks this computer at once only where the browser already lets it", () => {
  expect(findHere(true, true, "prompt")).toBe("ask");
  expect(findHere(false, true, "granted")).toBe("ask");
  expect(findHere(false, true, "prompt")).toBe("offer");
  expect(findHere(false, true, "unknown")).toBe("offer");
  expect(findHere(false, true, "denied")).toBe("blocked");
  // WebKit on an https page may not reach it however it is asked.
  expect(findHere(false, false, "granted")).toBe("none");
});

it("reads the permission by the first name the browser knows, and follows it", async () => {
  const status = new EventTarget() as PermissionStatus;
  Object.defineProperty(status, "state", { value: "prompt", writable: true });
  const asked: string[] = [];
  const query = async ({ name }: PermissionDescriptor) => {
    asked.push(name);
    if ((name as string) !== "local-network-access") throw new TypeError("unknown permission");
    return status;
  };
  const seen: LocalAccess[] = [];
  const stop = await localAccess({ query }, (a) => seen.push(a));
  (status as { state: string }).state = "granted";
  status.dispatchEvent(new Event("change"));
  stop();
  status.dispatchEvent(new Event("change"));
  expect(asked).toEqual(["loopback-network", "local-network-access"]);
  expect(seen).toEqual(["prompt", "granted"]);
  // A browser with no such permission cannot say.
  const none: LocalAccess[] = [];
  await localAccess(undefined, (a) => none.push(a));
  expect(none).toEqual(["unknown"]);
});
