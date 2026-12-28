import { create } from "@bufbuild/protobuf";
import { AgentSchema, CommandSchema, SessionCommandsSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { commandSuggestions, commandsFor, isCommand } from "./commands.ts";

const command = (name: string, description = "", argumentHint = "") =>
  create(CommandSchema, { name, description, argumentHint });

describe("commands", () => {
  const agent = create(AgentSchema, { commands: [command("help")] });

  it("fall back to the agent only without a session entry", () => {
    expect(commandsFor(agent, undefined)).toBe(agent.commands);
    expect(commandsFor(undefined, undefined)).toEqual([]);
    const session = create(SessionCommandsSchema, { commands: [command("review")] });
    expect(commandsFor(agent, session)).toBe(session.commands);
    expect(commandsFor(undefined, session)).toBe(session.commands);
    expect(commandsFor(agent, create(SessionCommandsSchema))).toEqual([]);
  });

  it("list compact for a session the Node compacts, once", () => {
    const plain = commandsFor(
      create(AgentSchema, { id: "codex", name: "Codex", commands: [command("help")] }),
      undefined,
      true,
    );
    expect(plain.map((c) => c.name)).toEqual(["compact", "help"]);
    expect(plain[0]?.argumentHint).toBe("");
    expect(plain[0]?.description).toContain("Codex");
    const anonymous = commandsFor(undefined, undefined, true);
    expect(anonymous[0]?.argumentHint).toBe("");
    expect(anonymous[0]?.description).toContain("Custom instructions");
    const instructed = create(AgentSchema, {
      id: "claude",
      name: "Claude",
      commands: [command("help")],
      compactInstructions: true,
    });
    const withHint = commandsFor(instructed, undefined, true)[0];
    expect(withHint?.argumentHint).toBe("[instructions]");
    expect(withHint?.description).toBe("Compact conversation");
    const own = create(AgentSchema, { commands: [command("compact"), command("help")] });
    expect(commandsFor(own, undefined, true)).toBe(own.commands);
  });

  it("put prefixes before substrings, keeping each in source order", () => {
    const commands = ["pre-review", "review", "code-review", "review-file", "help"].map((name) =>
      command(name),
    );
    expect(commandSuggestions(commands, "review").items.map((item) => item.label)).toEqual([
      "review",
      "review-file",
      "pre-review",
      "code-review",
    ]);
    expect(commandSuggestions(commands, "").items.map((item) => item.label)).toEqual(
      commands.map((c) => c.name),
    );
    expect(commandSuggestions(commands, "missing").items).toEqual([]);
  });

  it("match without case and mark the matching characters", () => {
    const commands = [command("pre-Review"), command("REVIEW")];
    expect(commandSuggestions(commands, "rEv").items).toEqual([
      { id: "REVIEW", label: "REVIEW", highlight: [0, 1, 2] },
      { id: "pre-Review", label: "pre-Review", highlight: [4, 5, 6] },
    ]);
    expect(commandSuggestions([command("🔧review")], "rev").items[0]?.highlight).toEqual([1, 2, 3]);
    expect(commandSuggestions(commands, "").items[0]?.highlight).toEqual([]);
  });

  it("include descriptions and argument hints only when present", () => {
    expect(commandSuggestions([command("review", "Review changes", "<file>")], "").items).toEqual([
      {
        id: "review",
        label: "review",
        description: "Review changes",
        detail: "<file>",
        highlight: [],
      },
    ]);
    expect(commandSuggestions([command("help")], "").items).toEqual([
      { id: "help", label: "help", highlight: [] },
    ]);
  });

  it("show at most 50 matches and count only matching commands", () => {
    const commands = Array.from({ length: 51 }, (_, n) => command(`review-${n}`));
    const capped = commandSuggestions([...commands, command("help")], "review");
    expect(capped.items).toHaveLength(50);
    expect(capped.items.at(-1)?.id).toBe("review-49");
    expect(capped.total).toBe(51);
    expect(commandSuggestions(commands.slice(0, 50), "")).not.toHaveProperty("total");
    expect(commandSuggestions(commands, "missing")).toEqual({ items: [] });
  });
});

it("tells a message that is only a command from words and paths", () => {
  for (const text of ["/compact", "/review 12", "/plugin:skill now", "/model opus-5"])
    expect(isCommand(text), text).toBe(true);
  for (const text of ["/tmp/x", "/Users/a", "fix /compact", "/review 1\nand more", "/", "/ x"])
    expect(isCommand(text), text).toBe(false);
});
