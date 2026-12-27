import { fromBinary } from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { expect, test, vi } from "vitest";
import { ownProvidersOf } from "./agents.ts";
import {
  AnswerRequestSchema,
  AppCommands,
  CreateSessionSchema,
  EditQueuedSchema,
  RenameNetworkSchema,
  ReorderQueueSchema,
  renameNetwork,
  SetAgentOwnSchema,
  UnqueueSchema,
} from "./index.ts";

test("renaming waits for the Node's command result and propagates failures", async () => {
  const reply = Promise.withResolvers<CommandOutcome>();
  const command = vi.fn((_method: string, _payload: Uint8Array) => reply.promise);
  const client = { command } as unknown as Remote;
  const done = vi.fn();
  const renamed = renameNetwork(client, "Avery Chen").then(done);
  const [method, payload] = command.mock.calls[0]!;
  expect(method).toBe("network.rename");
  expect(fromBinary(RenameNetworkSchema, payload).name).toBe("Avery Chen");
  await Promise.resolve();
  expect(done).not.toHaveBeenCalled();
  reply.resolve({ accepted: true, result: new Uint8Array() });
  await renamed;
  expect(done).toHaveBeenCalledOnce();
  command.mockResolvedValueOnce({ accepted: false, code: "denied", message: "not an owner" });
  await expect(renameNetwork(client, "Morgan Li")).rejects.toThrow("not an owner");
});

test("queue commands carry message ids and return the Node outcome", async () => {
  const sent: [string, Uint8Array][] = [];
  const outcome: CommandOutcome = { accepted: false, code: "invalid", message: "queue changed" };
  const client = {
    command(name: string, payload: Uint8Array): Promise<CommandOutcome> {
      sent.push([name, payload]);
      return Promise.resolve(outcome);
    },
  } as unknown as Remote;
  const app = new AppCommands(client);
  const id = 9007199254740993n;
  expect(await app.editQueued("s", id, "edited", "revision")).toBe(outcome);
  expect(await app.reorderQueue("s", [id + 1n, id])).toBe(outcome);
  const decision = { prompt: "apply", text: "Use the second option." };
  expect(await app.unqueue("s", id, true, decision)).toBe(outcome);
  expect(sent.map(([name]) => name)).toEqual(["queue.edit", "queue.reorder", "queue.remove"]);
  expect(fromBinary(UnqueueSchema, sent[2]![1])).toMatchObject({
    sessionId: "s",
    id,
    run: true,
    decision,
  });
  expect(fromBinary(EditQueuedSchema, sent[0]![1])).toMatchObject({
    sessionId: "s",
    id,
    text: "edited",
    attempt: "revision",
  });
  expect(fromBinary(ReorderQueueSchema, sent[1]![1])).toMatchObject({
    sessionId: "s",
    ids: [id + 1n, id],
  });
});

test("commands carry their payloads", async () => {
  const sent: [string, Uint8Array][] = [];
  const client = {
    command(name: string, payload: Uint8Array): Promise<CommandOutcome> {
      sent.push([name, payload]);
      return Promise.resolve({ accepted: true });
    },
  } as unknown as Remote;
  const app = new AppCommands(client);
  await app.createSession("s", "title", "/tmp/project", "claude");
  await app.answer("r", "allow");
  expect(sent.map(([n]) => n)).toEqual(["session.create", "request.answer"]);
  expect(fromBinary(CreateSessionSchema, sent[0]![1])).toMatchObject({
    id: "s",
    title: "title",
    cwd: "/tmp/project",
    agent: "claude",
  });
  expect(fromBinary(AnswerRequestSchema, sent[1]![1])).toMatchObject({
    requestId: "r",
    optionId: "allow",
    message: "",
  });
});

test("creation carries model and permission settings", async () => {
  const sent: Uint8Array[] = [];
  const app = new AppCommands({
    command: (_name: string, payload: Uint8Array) => {
      sent.push(payload);
      return Promise.resolve({ accepted: false, code: "invalid", message: "Invalid branch" });
    },
  } as unknown as Remote);
  expect(
    await app.createSession("s", "title", "/work/orchard", "codex", {
      permission: "ask",
      provider: "relay",
      model: "fast",
      effort: "",
    }),
  ).toMatchObject({ accepted: false, message: "Invalid branch" });
  expect(fromBinary(CreateSessionSchema, sent[0]!)).toMatchObject({
    cwd: "/work/orchard",
    permission: "ask",
    provider: "relay",
    model: "fast",
    effort: "",
  });
});

test("own provider switches use declared structured associations, not account text or model ids", () => {
  expect(
    ownProvidersOf({
      ownProvidersSupported: true,
      ownProviders: [
        { id: "native/provider", name: "Provider, API key", models: ["model/with/slash"] },
      ],
    } as never),
  ).toEqual([{ id: "native/provider", label: "Provider, API key" }]);
  expect(
    ownProvidersOf({
      ownProvidersSupported: false,
      ownProviders: [],
      account: { label: "magpie (API key), sanai (API key)" },
    } as never),
  ).toEqual([]);
});

test("own provider visibility names the agent and provider", async () => {
  const sent: [string, Uint8Array][] = [];
  const app = new AppCommands({
    command: (name: string, payload: Uint8Array) => {
      sent.push([name, payload]);
      return Promise.resolve({ accepted: true });
    },
  } as unknown as Remote);
  await app.setOwnProviderShown("pi", "magpie", false);
  expect(sent[0]![0]).toBe("agent.setOwn");
  expect(fromBinary(SetAgentOwnSchema, sent[0]![1])).toMatchObject({
    agent: "pi",
    provider: "magpie",
    show: false,
  });
});
