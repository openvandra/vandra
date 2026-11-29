import { expect, test } from "vitest";
import { microphone, microphoneChoices } from "./microphone.ts";

const names = {
  systemDefault: "System default",
  numbered: (n: number) => `Microphone ${n}`,
  missing: "Unplugged",
};
const input = (deviceId: string, label = "") => ({ kind: "audioinput" as const, deviceId, label });

test("offers the default first and each input once", () => {
  const devices = [
    input("default", "Default - Built-in"),
    input("communications", "Communications - Built-in"),
    input("a", "Built-in"),
    input("b", "Loopback"),
    { kind: "audiooutput" as const, deviceId: "c", label: "Speakers" },
  ];
  expect(microphoneChoices(devices, "", names)).toEqual([
    { id: "", label: "System default" },
    { id: "a", label: "Built-in" },
    { id: "b", label: "Loopback" },
  ]);
});

test("numbers inputs whose labels are held back, and keeps an unplugged choice", () => {
  expect(microphoneChoices([input("a"), input("b")], "gone", names)).toEqual([
    { id: "", label: "System default" },
    { id: "a", label: "Microphone 1" },
    { id: "b", label: "Microphone 2" },
    { id: "gone", label: "Unplugged" },
  ]);
});

test("remembers the choice in its store", () => {
  const held = new Map<string, string>();
  const store = {
    getItem: (k: string) => held.get(k) ?? null,
    setItem: (k: string, v: string) => void held.set(k, v),
  };
  microphone(store).set("b");
  expect(microphone(store).id).toBe("b");
  expect(microphone().id).toBe("");
});
