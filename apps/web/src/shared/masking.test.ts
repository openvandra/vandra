import { afterEach, expect, it, vi } from "vitest";
import {
  copyPrivateText,
  identifierParts,
  maskFolder,
  masking,
  maskingPreference,
  maskSelection,
  maskText,
  privateText,
} from "./masking.ts";

const home = (user: string) => `/home/${user}`;

afterEach(() => {
  masking.set(false);
  vi.unstubAllGlobals();
});

it("starts off, remembers the choice and invalidates earlier reveals", () => {
  const values = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => values.get(k),
    setItem: (k: string, v: string) => values.set(k, v),
  });
  const pref = maskingPreference();
  expect(pref.get().enabled).toBe(false);
  const notify = vi.fn();
  const unsubscribe = pref.subscribe(notify);
  pref.set(true);
  const first = pref.get();
  expect(maskingPreference().get().enabled).toBe(true);
  unsubscribe();
  pref.set(false);
  expect(maskingPreference().get().enabled).toBe(false);
  pref.set(true);
  expect(pref.get()).not.toBe(first);
  expect(notify).toHaveBeenCalledTimes(1);
});

it("still masks on this page if storage is blocked", () => {
  const deny = () => {
    throw new Error("denied");
  };
  vi.stubGlobal("localStorage", { getItem: deny, setItem: deny });
  const pref = maskingPreference();
  pref.set(true);
  expect(pref.get().enabled).toBe(true);
});

it("masks home segments, including a home used as the project itself", () => {
  expect(maskText("home//short/work")).toBe("home//***/work");
  expect(maskText(`${home("short")}/work`)).toBe("/home/***/work");
  expect(maskText(["", "Users", "Test User", "work"].join("/"))).toBe("/Users/***/work");
  expect(maskText(["C:", "Users", "Test User", "work"].join("\\"))).toBe(
    String.raw`C:\Users\***\work`,
  );
  expect(maskFolder("short", `${home("short")}/`)).toBe("***");
  expect(maskFolder("project", `${home("short")}/project`)).toBe("project");
  expect(maskText("/work/homestead/project")).toBe("/work/homestead/project");
});

it("masks home usernames in abbreviated paths that distinguish duplicate project names", () => {
  expect(maskFolder("alex/app", `${home("alex")}/app`)).toBe("***/app");
  expect(maskFolder("Test User/app", ["C:", "Users", "Test User", "app"].join("\\"))).toBe(
    "***/app",
  );
  expect(maskFolder("app", `${home("app")}/app`)).toBe("app");
  expect(maskFolder("alex/app", "/work/alex/app")).toBe("alex/app");
});

it("hides email addresses in headings without exposing their length", () => {
  expect(maskText("Profile: a+b@example.invalid and long@example.invalid")).toBe(
    "Profile: *** and ***",
  );
});

it("separates each occurrence from a title's other identifiers, including repeated values", () => {
  const text = `${home("alpha")}/work · a@example.invalid · a@example.invalid`;
  const parts = identifierParts(text);
  expect(parts.map((part) => part.text).join("")).toBe(text);
  expect(parts.filter((part) => part.hidden).map((part) => part.text)).toEqual([
    "alpha",
    "a@example.invalid",
    "a@example.invalid",
  ]);
  expect(maskText(text)).toBe("/home/***/work · *** · ***");
});

it("keeps a home name and adjacent title identifiers separate", () => {
  for (const user of ["alpha", "First Last", "user@example.invalid"]) {
    const parts = identifierParts(`/home/${user} · a@example.invalid · b@example.invalid`);
    expect(parts.filter((p) => p.hidden).map((p) => p.text)).toEqual([
      user,
      "a@example.invalid",
      "b@example.invalid",
    ]);
  }
});

it("conceals arbitrary output even when the identifier is fragmented or styled", () => {
  for (const text of [
    "unknown host orchard",
    "…ample.invalid",
    "prefix\nraw reply",
    "\x1b[31muser",
  ]) {
    expect(privateText(text, true)).toBe("***");
    expect(privateText(text, false)).toBe(text);
  }
  expect(privateText("", true)).toBe("");
});

it("checks the current mode on every clipboard write and blocks rich selections", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const event = {
    preventDefault: vi.fn(),
    stopImmediatePropagation: vi.fn(),
    clipboardData: { setData: vi.fn() },
  };
  const copy = () => maskSelection(event as unknown as ClipboardEvent);
  const path = home("orchard");
  masking.set(true);
  await copyPrivateText(path);
  expect(writeText.mock.calls).toEqual([["***"]]);
  copy();
  expect(event.preventDefault).toHaveBeenCalledOnce();
  expect(event.stopImmediatePropagation).toHaveBeenCalledOnce();
  expect(event.clipboardData.setData).toHaveBeenCalledWith("text/plain", "***");
  masking.set(false);
  await copyPrivateText(path);
  expect(writeText).toHaveBeenLastCalledWith(path);
  copy();
  expect(event.preventDefault).toHaveBeenCalledOnce();
});

it("rechecks retained errors when screen sharing starts or stops", () => {
  const reply = new Error(`orchard.invalid refused access\n${home("orchard")}`);
  const details = () => privateText(reply.message);
  const seen = [details()];
  const stop = masking.subscribe(() => seen.push(details()));
  try {
    masking.set(true);
    masking.set(false);
    expect(seen).toEqual([reply.message, "***", reply.message]);
  } finally {
    stop();
  }
});
