import { Uncertain } from "@bowl42/keywire/state";
import { expect, it, vi } from "vitest";
import { startConversation, uncertainCode } from "./startConversation.ts";

const start = {
  prepareCwd: async () => "/work",
  id: "s",
  choices: { agent: "a", provider: "", model: "m", effort: "", permission: "" },
  terminal: false,
};

it("starts the conversation with its first message and files in one command", async () => {
  const createSession = vi.fn().mockResolvedValue({ accepted: true });
  const files = [{ blob: "upload/x", name: "x.txt", at: 3 }];
  const out = await startConversation({ ...start, commands: { createSession }, text: "Hi", files });
  expect(out.accepted).toBe(true);
  expect(createSession).toHaveBeenCalledTimes(1);
  expect(createSession).toHaveBeenCalledWith(
    "s",
    "Hi",
    "/work",
    "a",
    expect.objectContaining({ model: "m", prompt: "Hi" }),
    files,
  );
});

it("says a lost answer is uncertain, not refused, and does not start again", async () => {
  const createSession = vi.fn().mockRejectedValue(new Uncertain(new Uint8Array(16), "lost"));
  const out = await startConversation({
    ...start,
    commands: { createSession },
    text: "Hi",
    files: [],
  });
  expect(out).toMatchObject({ accepted: false, code: uncertainCode });
  expect(createSession).toHaveBeenCalledTimes(1);
});
