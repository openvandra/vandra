import { create } from "@bufbuild/protobuf";
import { VoiceEngineKind, VoiceSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { formOf, savingOf } from "./voiceForm.ts";

const volcHeld = create(VoiceSchema, {
  kind: VoiceEngineKind.VOLC,
  volc: { keyHint: "…a1b2", resourceId: "volc.bigasr.sauc.duration" },
});

test("a held secret is kept only for the same engine and way of signing in", () => {
  const form = formOf(volcHeld);
  expect(savingOf(form, volcHeld)).toMatchObject({
    kind: "save",
    voice: {
      kind: VoiceEngineKind.VOLC,
      volc: { apiKey: "", resourceId: "volc.bigasr.sauc.duration" },
    },
  });
  expect(savingOf({ ...form, signIn: "access", appKey: "app-1" }, volcHeld)).toEqual({
    kind: "none",
    missing: "accessKey",
  });
  // A new engine needs its own secret: none is sent, none is needed.
  expect(savingOf({ ...form, engine: "volc" }, undefined)).toEqual({
    kind: "none",
    missing: "apiKey",
  });
});

test("a WebSocket engine needs ws:// or wss:// URLs, and its token can be cleared", () => {
  const form = { ...formOf(undefined), engine: "ws" as const };
  for (const wsUrls of [[], [" "], ["wss://asr.example", "https://asr.example"]]) {
    expect(savingOf({ ...form, wsUrls }, undefined)).toMatchObject({ missing: "wsUrl" });
  }
  const wsUrls = [" ws://10.0.0.5/stream ", "", "wss://asr.example/stream", "ws://10.0.0.5/stream"];
  expect(savingOf({ ...form, wsUrls, clearToken: true }, undefined)).toMatchObject({
    kind: "save",
    voice: {
      kind: VoiceEngineKind.WS,
      ws: { urls: ["ws://10.0.0.5/stream", "wss://asr.example/stream"], clearToken: true },
    },
  });
});

test("off removes a setting held, and with none does nothing", () => {
  expect(savingOf({ ...formOf(volcHeld), engine: "off" }, volcHeld)).toEqual({ kind: "remove" });
  expect(savingOf(formOf(undefined), undefined)).toEqual({ kind: "none" });
});
