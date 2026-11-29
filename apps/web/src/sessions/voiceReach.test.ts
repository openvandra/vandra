import { create } from "@bufbuild/protobuf";
import { VoiceEngineKind, VoiceReachSchema, VoiceSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { noneReaches, reachOf } from "./voiceReach.ts";

const held = create(VoiceSchema, {
  kind: VoiceEngineKind.WS,
  ws: { urls: ["ws://10.0.0.5/asr", "wss://asr.example/asr"] },
  changedMs: 20n,
});
const reach = (r: object) => create(VoiceReachSchema, { changedMs: 20n, ...r });

test("a Node's reach names the address it uses, but not one of another setting", () => {
  const far = "wss://asr.example/asr";
  expect(reachOf(reach({ reachable: true, url: far, latencyMs: 58 }), held)).toEqual({
    url: far,
    latencyMs: 58,
  });
  expect(reachOf(reach({ reachable: true, url: far, changedMs: 10n }), held)).toEqual({});
  expect(reachOf(reach({ reachable: true, url: "ws://gone.example/asr" }), held)).toEqual({});
  const byDefault = create(VoiceSchema, { kind: VoiceEngineKind.VOLC, volc: {}, changedMs: 20n });
  expect(
    reachOf(reach({ reachable: true, url: "wss://default.example" }), byDefault),
  ).toMatchObject({
    url: "wss://default.example",
  });
});

test("none reaches only when every Node that said reaches nothing", () => {
  expect(noneReaches([undefined], held)).toBe(false);
  expect(noneReaches([reach({}), undefined], held)).toBe(true);
  expect(noneReaches([reach({}), reach({ reachable: true })], held)).toBe(false);
  expect(noneReaches([reach({ reachable: true, changedMs: 10n }), reach({})], held)).toBe(true);
});
