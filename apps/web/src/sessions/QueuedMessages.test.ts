import { create } from "@bufbuild/protobuf";
import type { CommandOutcome } from "@openvandra/keywire/state";
import { QueuedMessageSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import { noSteerMessage, unqueueForEdit } from "./QueuedMessages.tsx";
import { appendDraft } from "./SessionComposer.tsx";

const session = { id: "session" };
const message = create(QueuedMessageSchema, {
  id: 3n,
  text: "Queued text",
  attachments: [{ blob: "upload/example", name: "file.txt" }],
});

describe("editing in the composer", () => {
  it("waits for the Node to accept removal before loading text and attachments", async () => {
    const pending = Promise.withResolvers<CommandOutcome>();
    const commands = { unqueue: vi.fn(() => pending.promise) };
    const load = vi.fn();
    const editing = unqueueForEdit(commands, session.id, message, load);
    expect(commands.unqueue).toHaveBeenCalledWith("session", 3n, false);
    expect(load).not.toHaveBeenCalled();
    pending.resolve({ accepted: true });
    await editing;
    expect(load).toHaveBeenCalledExactlyOnceWith(message.text, message.attachments);
  });

  it("puts a queued compaction back as the text that queues one again", async () => {
    const commands = { unqueue: vi.fn(async (): Promise<CommandOutcome> => ({ accepted: true })) };
    const load = vi.fn();
    const compaction = create(QueuedMessageSchema, {
      id: 4n,
      command: { kind: { case: "compact", value: { sessionId: session.id } } },
    });
    await unqueueForEdit(commands, session.id, compaction, load);
    expect(load).toHaveBeenCalledExactlyOnceWith("/compact", []);
  });

  it("returns rejections without touching the composer", async () => {
    const rejection: CommandOutcome = { accepted: false, code: "not_found", message: "Gone" };
    const commands = { unqueue: vi.fn(async () => rejection) };
    const load = vi.fn();
    expect(await unqueueForEdit(commands, session.id, message, load)).toEqual(rejection);
    expect(load).not.toHaveBeenCalled();
  });

  it("preserves a current draft when loading or restoring a rejected send", () => {
    const chip = { type: "attachment" as const, id: "file", name: "file.txt" };
    expect(appendDraft(["Current", chip], ["Queued"])).toEqual(["Current", chip, "\n\n", "Queued"]);
    expect(appendDraft(["Rejected"], ["Queued", chip])).toEqual([
      "Rejected",
      "\n\n",
      "Queued",
      chip,
    ]);
    expect(appendDraft([], ["Queued"])).toEqual(["Queued"]);
    expect(appendDraft(["Current"], [])).toEqual(["Current"]);
  });

  it("uses a generic subject for noSteerMessage when agent name is unavailable", () => {
    expect(noSteerMessage("Antigravity")).toBe(
      "Antigravity doesn't support steering mid-turn; queued messages will run after this turn.",
    );
    expect(noSteerMessage("")).toBe(
      "This agent doesn't support steering mid-turn; queued messages will run after this turn.",
    );
  });
});
