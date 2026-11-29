import { create } from "@bufbuild/protobuf";
import { AgentSchema, PermissionLevelSchema, ProviderSchema, StartChoiceSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { fitChoice, sentPrompt } from "./startChoice.ts";

const agent = (id: string, levels: string[]) =>
  create(AgentSchema, {
    id,
    permissions: levels.map((l) => create(PermissionLevelSchema, { id: l })),
  });

it("keeps a choice to what the Node it moves to offers", () => {
  const choice = create(StartChoiceSchema, {
    agent: "claude",
    provider: "p1",
    model: "m",
    effort: "high",
    permission: "full",
  });
  const codex = agent("codex", ["read-only", "full"]);
  const kept = fitChoice(
    choice,
    [codex, agent("claude", ["ask", "full"])],
    [create(ProviderSchema, { id: "p1" })],
  );
  expect(kept).toMatchObject({ agent: "claude", provider: "p1", model: "m", permission: "full" });
  const moved = fitChoice(choice, [codex], []);
  expect(moved).toMatchObject({
    agent: "codex",
    provider: "",
    model: "",
    effort: "",
    permission: "full",
  });
  expect(fitChoice({ ...choice, permission: "ask" }, [codex], []).permission).toBe("read-only");
});

it("sends the prompt back only as the user changed it", () => {
  expect(sentPrompt("", "go")).toBe("");
  expect(sentPrompt("go", "go")).toBe("");
  expect(sentPrompt("  ", "go")).toBe("");
  expect(sentPrompt("go further", "go")).toBe("go further");
});
