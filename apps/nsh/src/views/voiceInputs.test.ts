import { expect, test } from "nsh/test";
import { formOf } from "../../../web/src/sessions/voiceForm.ts";
import { voiceInputsValid } from "./VoiceSettings.tsx";

test("voice settings bound credentials and address lists before submission", () => {
  const form = { ...formOf(undefined), engine: "ws" as const, wsUrls: ["wss://example.com/"] };
  expect(voiceInputsValid(form)).toBe(true);
  expect(voiceInputsValid({ ...form, token: "x".repeat(4097) })).toBe(false);
  expect(voiceInputsValid({ ...form, wsUrls: ["x".repeat(2049)] })).toBe(false);
  expect(voiceInputsValid({ ...form, wsUrls: Array(9).fill("wss://example.com/") })).toBe(false);
  expect(voiceInputsValid({ ...form, engine: "off", token: "x".repeat(4097) })).toBe(true);
});
