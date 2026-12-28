import { create } from "@bufbuild/protobuf";
import { ProviderModelMetaSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  compareModelVersions,
  compileModelPattern,
  formatContextWindow,
  groupModelsByMaker,
  isFreeModel,
  isFreeModelId,
  makerOfModel,
  patternMatchedIds,
  sortModelIdsNewestFirst,
} from "./modelOrder.ts";

describe("modelOrder", () => {
  it("groups models by maker and sorts newest versions first", () => {
    expect(makerOfModel("claude-opus-4-6")).toBe("anthropic");
    expect(makerOfModel("openai/gpt-5.4")).toBe("openai");
    expect(makerOfModel("gemini-2.5-pro")).toBe("google");
    expect(makerOfModel("deepseek-r1")).toBe("deepseek");
    expect(makerOfModel("qwen3-coder")).toBe("qwen");
    expect(makerOfModel("glm-5-free")).toBe("zhipu");
    expect(makerOfModel("custom-xyz")).toBe("other");

    // 5.10 > 5.9, stable > preview, alias > dated snapshot, newer snapshot > older snapshot
    expect(compareModelVersions("gpt-5.10", "gpt-5.9")).toBeLessThan(0);
    expect(compareModelVersions("gemini-2.5-pro", "gemini-2.5-pro-preview")).toBeLessThan(0);
    expect(compareModelVersions("claude-sonnet-4-5", "claude-sonnet-4-5-20250929")).toBeLessThan(0);
    expect(
      compareModelVersions("claude-sonnet-4-5-20250929", "claude-sonnet-4-5-20250514"),
    ).toBeLessThan(0);

    const groups = groupModelsByMaker([
      { id: "gpt-4.1" },
      { id: "claude-3-5-sonnet" },
      { id: "claude-opus-4-6" },
      { id: "gpt-5.4" },
      { id: "custom-10" },
      { id: "custom-2" },
    ]);
    expect(groups.map((g) => g.maker)).toEqual(["anthropic", "openai", "other"]);
    expect(groups[0]?.items.map((x) => x.id)).toEqual(["claude-opus-4-6", "claude-3-5-sonnet"]);
    expect(groups[1]?.items.map((x) => x.id)).toEqual(["gpt-5.4", "gpt-4.1"]);
    expect(groups[2]?.items.map((x) => x.id)).toEqual(["custom-2", "custom-10"]);

    expect(
      sortModelIdsNewestFirst([
        "odd-1",
        "gpt-4.1",
        "claude-3-5-sonnet",
        "gpt-5.4",
        "claude-opus-4-6",
      ]),
    ).toEqual(["odd-1", "gpt-5.4", "gpt-4.1", "claude-opus-4-6", "claude-3-5-sonnet"]);
  });

  it("prefers authoritative modelwire metadata for publisher, free status, and created order", () => {
    const metaMap = {
      "opaque-alpha": create(ProviderModelMetaSchema, {
        publisher: "xai",
        createdMs: 1700000000000n,
        free: true,
        price: "Free",
      }),
      "opaque-beta": create(ProviderModelMetaSchema, {
        publisher: "xai",
        createdMs: 1750000000000n,
      }),
      "paid-model:free": create(ProviderModelMetaSchema, {
        free: false,
        price: "$1 / $2",
      }),
    };

    expect(makerOfModel("opaque-alpha", metaMap["opaque-alpha"])).toBe("xai");
    expect(isFreeModel("opaque-alpha", metaMap["opaque-alpha"])).toBe(true);
    expect(isFreeModel("paid-model:free", metaMap["paid-model:free"])).toBe(false);
    expect(sortModelIdsNewestFirst(["opaque-alpha", "opaque-beta"], metaMap)).toEqual([
      "opaque-beta",
      "opaque-alpha",
    ]);
    expect([
      ...patternMatchedIds(["free:*"], ["opaque-alpha", "paid-model:free"], metaMap),
    ]).toEqual(["opaque-alpha"]);
    expect(formatContextWindow(200_000n)).toBe("200K");
    expect(formatContextWindow(1_048_576n)).toBe("1M");
  });

  it("identifies free models without false positives and evaluates glob/regex patterns", () => {
    expect(isFreeModelId("qwen/qwen3:free")).toBe(true);
    expect(isFreeModelId("glm-5-free")).toBe(true);
    expect(isFreeModelId("freedom-7b")).toBe(false);

    expect(compileModelPattern("re:[bad").ok).toBe(false);
    const matched = patternMatchedIds(
      ["*claude*", "re:^gpt-5", "free:*qwen*"],
      ["claude-opus-4-6", "gpt-5.4", "gpt-4o", "qwen/qwen3:free", "qwen/qwen3-coder"],
    );
    expect([...matched]).toEqual(["claude-opus-4-6", "gpt-5.4", "qwen/qwen3:free"]);
  });
});
