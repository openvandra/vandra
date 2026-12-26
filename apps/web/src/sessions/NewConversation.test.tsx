// @vitest-environment happy-dom

import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  AgentSchema,
  AgentState,
  type AppCommands,
  ProviderKind,
  ProviderSchema,
} from "@vandra/app";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { rememberDraftPick } from "./draftPick.ts";
import { keepDraft } from "./drafts.ts";
import { NewConversation } from "./NewConversation.tsx";
import type { PlanLimits } from "./planLimits.ts";

const emptyLimits: PlanLimits = new Map();

describe("NewConversation local agent account send guard", () => {
  afterEach(() => {
    localStorage.clear();
  });

  async function renderNewConversation(
    nodeKey: string,
    providers: ReturnType<typeof create<typeof ProviderSchema>>[],
    pickedProvider: string,
  ) {
    const start = vi.fn(async () => ({ accepted: true as const }));
    const agent = create(AgentSchema, {
      id: "agy-acp",
      name: "Antigravity",
      agentAccounts: true,
      models: [{ id: "default-model", name: "Default" }],
    });
    rememberDraftPick(nodeKey, { agent: "agy-acp", provider: pickedProvider });
    keepDraft(`${nodeKey}/new/`, {
      value: ["hello world"],
      uploads: new Map(),
    });
    const container = document.body.appendChild(document.createElement("div"));
    const root = createRoot(container);
    const client = {
      state: "connected",
      query: vi.fn(async () => new Uint8Array()),
      command: vi.fn(async () => ({ accepted: true })),
    } as unknown as Remote;
    const commands = { start } as unknown as AppCommands;

    root.render(
      <NewConversation
        client={client}
        commands={commands}
        agents={[agent]}
        terminals={[]}
        providers={providers}
        limits={emptyLimits}
        synced={true}
        project={null}
        nodeKey={nodeKey}
        nodes={[
          {
            key: nodeKey,
            name: "mac",
            state: "connected",
            endpoints: [],
            retries: 0,
            path: undefined,
            via: undefined,
          },
        ]}
        rows={[]}
        header={<div />}
        onPlacePick={() => {}}
        onOpenPath={async () => ({ accepted: true })}
      />,
    );

    const sendButton = await vi.waitFor(() => {
      const btn = container.querySelector<HTMLButtonElement>('button[aria-label="Send"]');
      if (!btn) throw new Error("Send button not found");
      return btn;
    });

    return {
      sendButton,
      start,
      cleanup: () => {
        root.unmount();
        container.remove();
      },
    };
  }

  const isDisabled = (btn: HTMLButtonElement) =>
    btn.disabled || btn.getAttribute("aria-disabled") === "true";

  it("disables the send button when the remembered local agent account was deleted or signed out", async () => {
    const deleted = await renderNewConversation("node-del", [], "acct-deleted");
    try {
      expect(isDisabled(deleted.sendButton)).toBe(true);
      deleted.sendButton.click();
      expect(deleted.start).not.toHaveBeenCalled();
    } finally {
      deleted.cleanup();
    }

    const signedOutProvider = create(ProviderSchema, {
      id: "acct-out",
      name: "Work",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
      state: AgentState.SIGNED_OUT,
    });
    const signedOut = await renderNewConversation("node-out", [signedOutProvider], "acct-out");
    try {
      expect(isDisabled(signedOut.sendButton)).toBe(true);
      signedOut.sendButton.click();
      expect(signedOut.start).not.toHaveBeenCalled();
    } finally {
      signedOut.cleanup();
    }

    const readyProvider = create(ProviderSchema, {
      id: "acct-ok",
      name: "Work",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
      state: AgentState.READY,
      accountModels: [{ id: "acct-model", name: "Account Model" }],
    });
    const ready = await renderNewConversation("node-ok", [readyProvider], "acct-ok");
    try {
      expect(isDisabled(ready.sendButton)).toBe(false);
    } finally {
      ready.cleanup();
    }
  });
});
