import { create } from "@bufbuild/protobuf";
import type { CommandOutcome } from "@openvandra/keywire/state";
import { QueuedMessageSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import { chips, queueable, ready, type Upload } from "./attachments.ts";
import { draftGeneration, keepDraft, takeDraft } from "./drafts.ts";
import {
  createQueuedEditGuard,
  saveQueuedEdit,
  shouldUnqueueForEdit,
  unqueueForEdit,
} from "./QueuedMessages.tsx";
import {
  appendDraft,
  draftValueToPersist,
  releaseEditTransition,
  restoreDraftAfterEdit,
  settleEditSave,
  uploadsToKeep,
} from "./SessionComposer.tsx";

const session = { id: "session" };

describe("editing queued messages in the composer", () => {
  it("updates the queued message in place and clears edit state only after acceptance", async () => {
    const pending = Promise.withResolvers<CommandOutcome>();
    const commands = { editQueued: vi.fn(() => pending.promise) };
    const saved = vi.fn();
    const editing = saveQueuedEdit(commands, session.id, 3n, "Edited text", saved);
    expect(commands.editQueued).toHaveBeenCalledWith("session", 3n, "Edited text");
    expect(saved).not.toHaveBeenCalled();
    pending.resolve({ accepted: true });
    expect(await editing).toEqual({ accepted: true });
    expect(saved).toHaveBeenCalledOnce();
  });

  it("keeps edit state when the Node rejects the update", async () => {
    const rejection: CommandOutcome = { accepted: false, code: "not_found", message: "Gone" };
    const commands = { editQueued: vi.fn(async () => rejection) };
    const saved = vi.fn();
    expect(await saveQueuedEdit(commands, session.id, 3n, "Edited text", saved)).toEqual(rejection);
    expect(saved).not.toHaveBeenCalled();
  });

  it("blocks switching queued edits while a save is in flight and ignores stale completions", async () => {
    const guard = createQueuedEditGuard();
    const pending = Promise.withResolvers<CommandOutcome>();
    const commands = { editQueued: vi.fn(() => pending.promise) };
    let active: bigint | undefined = 1n;
    const onSaved = (id: bigint) => {
      if (active === id) active = undefined;
    };

    const saveA = guard.save(commands, session.id, 1n, "Edited A", onSaved);
    expect(guard.isSaving()).toBe(true);
    expect(guard.canStart()).toBe(false);
    // Starting another save while A is in flight is rejected without calling the Node.
    expect(await guard.save(commands, session.id, 2n, "Edited B", onSaved)).toMatchObject({
      accepted: false,
      code: "busy",
    });
    expect(commands.editQueued).toHaveBeenCalledTimes(1);

    pending.resolve({ accepted: true });
    expect(await saveA).toEqual({ accepted: true });
    expect(active).toBeUndefined();
    expect(guard.canStart()).toBe(true);

    // Even if active edit moved to B, a late completion from A must not clear B or prepend A's text.
    const lateReject = settleEditSave(false, ["Editing B"], ["Edited A"], ["Draft"], false);
    expect(lateReject).toEqual(["Editing B"]);
    const lateAccept = settleEditSave(false, ["Editing B"], ["Edited A"], ["Draft"], true);
    expect(lateAccept).toEqual(["Editing B"]);
  });

  it("retains attached draft uploads across typing during a queued edit for both save and cancel", () => {
    const chip = { type: "attachment" as const, id: "u1", name: "report.pdf" };
    const savedDraft = ["Check this ", chip];
    const uploads = new Map<string, Upload>([["u1", { state: "done", blob: "blob/1" }]]);

    // Typing a character while editing queued text must keep the saved draft's upload.
    const retained = uploadsToKeep(["Edited queued text!"], savedDraft);
    const wanted = new Set(chips(retained).map((c) => c.id));
    for (const id of [...uploads.keys()]) {
      if (!wanted.has(id)) uploads.delete(id);
    }

    // Cancelling restores savedDraft with its upload still ready and queueable.
    expect(ready(savedDraft, uploads)).toBe(true);
    expect(queueable(savedDraft, uploads)).toBe(true);

    // Saving restores savedDraft with its upload still ready and queueable.
    const afterSave = settleEditSave(true, [], ["Edited queued text!"], savedDraft, true);
    expect(afterSave).toEqual(savedDraft);
    expect(ready(afterSave, uploads)).toBe(true);
    expect(queueable(afterSave, uploads)).toBe(true);
  });

  it("preserves both the pre-edit draft and newly typed text after saving", () => {
    const chip = { type: "attachment" as const, id: "u1", name: "report.pdf" };
    expect(restoreDraftAfterEdit([], ["Draft"])).toEqual(["Draft"]);
    expect(restoreDraftAfterEdit(["New"], ["Draft", chip])).toEqual(["Draft", chip, "\n\n", "New"]);
    expect(restoreDraftAfterEdit(["New"], [])).toEqual(["New"]);
    expect(restoreDraftAfterEdit([], [])).toEqual([]);
  });

  it("retains a submitted queued edit when the message leaves the queue while saving", () => {
    const chip = { type: "attachment" as const, id: "u1", name: "report.pdf" };
    const savedDraft = ["Original draft ", chip];
    const submittedEdit = ["Submitted edit"];
    const released = releaseEditTransition({
      editing: true,
      token: 2,
      current: ["Typed while saving"],
      savedDraft,
      pendingEdit: submittedEdit,
    });
    expect(released).toEqual({
      editing: false,
      token: 3,
      current: ["Original draft ", chip, "\n\n", "Submitted edit", "\n\n", "Typed while saving"],
      savedDraft: [],
      pendingEdit: [],
    });
    // When the composer was cleared on submit and nothing else was typed,
    // releasing still preserves both the pre-edit draft and the submitted edit.
    const releasedEmpty = releaseEditTransition({
      editing: true,
      token: 2,
      current: [],
      savedDraft,
      pendingEdit: submittedEdit,
    });
    expect(releasedEmpty?.current).toEqual(["Original draft ", chip, "\n\n", "Submitted edit"]);
  });

  it("unqueues queued compactions back to /compact instead of opening an empty edit", async () => {
    const compact = create(QueuedMessageSchema, {
      id: 7n,
      command: { kind: { case: "compact", value: {} } },
    });
    const plain = create(QueuedMessageSchema, { id: 8n, text: "Follow up" });
    expect(shouldUnqueueForEdit(compact)).toBe(true);
    expect(shouldUnqueueForEdit(plain)).toBe(false);

    const commands = { unqueue: vi.fn(async (): Promise<CommandOutcome> => ({ accepted: true })) };
    const load = vi.fn();
    expect(await unqueueForEdit(commands, session.id, compact, load)).toEqual({ accepted: true });
    expect(commands.unqueue).toHaveBeenCalledWith("session", 7n, false);
    expect(load).toHaveBeenCalledWith("/compact", []);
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

  it("persists the pre-edit draft instead of queued edit text across session switches", () => {
    const chip = { type: "attachment" as const, id: "u1", name: "report.pdf" };
    const savedDraft = ["Original draft ", chip];
    const queuedText = ["Queued message text"];
    expect(draftValueToPersist(true, queuedText, savedDraft)).toEqual(savedDraft);
    expect(draftValueToPersist(false, queuedText, savedDraft)).toEqual(queuedText);
  });

  it("promotes an edited queued message to a persisted draft when it leaves the queue and restores it after navigation", () => {
    const chip = { type: "attachment" as const, id: "u1", name: "report.pdf" };
    const savedDraft = ["Original draft ", chip];
    const uploadedAt = Date.now();
    const uploads = new Map<string, Upload>([
      ["u1", { state: "done", blob: "blob/1", uploadedAt }],
    ]);
    const key = "session-nav-restore-test";
    const gen0 = draftGeneration(key);

    // 1. User starts editing a queued message while a pre-edit draft with an upload exists.
    const inFlightToken = 1;
    const editedWhileQueued = ["Edited queued text"];

    // 2. The queued message starts running and leaves the queue.
    const released = releaseEditTransition({
      editing: true,
      token: inFlightToken,
      current: editedWhileQueued,
      savedDraft,
    });
    expect(released).toBeDefined();
    expect(released!.editing).toBe(false);
    expect(released!.token).toBe(inFlightToken + 1);
    expect(released!.savedDraft).toEqual([]);
    expect(released!.current).toEqual(["Original draft ", chip, "\n\n", "Edited queued text"]);

    // Uploads referenced by the promoted draft are retained.
    const keptIds = new Set(chips(released!.current).map((c) => c.id));
    expect(keptIds.has("u1")).toBe(true);

    // Any late completion from the superseded save token is ignored.
    expect(
      settleEditSave(
        released!.token === inFlightToken,
        released!.current,
        editedWhileQueued,
        savedDraft,
        false,
      ),
    ).toEqual(released!.current);

    // 3. User keeps typing in what is now an ordinary draft, then navigates away.
    const continued = [...released!.current, " + more typing"];
    const gen1 = keepDraft(key, { value: continued, uploads }, gen0, true);
    const persistedOnLeave = draftValueToPersist(
      released!.editing,
      continued,
      released!.savedDraft,
    );
    keepDraft(key, { value: persistedOnLeave, uploads }, gen1, false);

    // 4. Returning to the conversation restores both the continued draft text and upload.
    const restored = takeDraft(key);
    expect(restored?.value).toEqual([
      "Original draft ",
      chip,
      "\n\n",
      "Edited queued text",
      " + more typing",
    ]);
    expect(restored?.uploads.get("u1")).toEqual({ state: "done", blob: "blob/1", uploadedAt });
  });
});
