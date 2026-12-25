// @vitest-environment happy-dom

import { create, toBinary } from "@bufbuild/protobuf";
import {
  Failure,
  type Mirror,
  type Remote,
  type Row,
  type RowChanges,
} from "@openvandra/keywire/state";
import { UPDATE, type Update, UpdateFailureReason, UpdateSchema, UpdateState } from "@vandra/app";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { SidebarProvider } from "@/components/ui/sidebar";
import { Latency } from "../node/latency.ts";
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { NodesPage } from "./NodesPage.tsx";
import { updateError } from "./update.ts";

const nodeKey = "a".repeat(64);
const ownKey = "b".repeat(64);

const makeUpdate = (fields: Parameters<typeof create<typeof UpdateSchema>>[1]) =>
  create(UpdateSchema, { version: "1.0.0", state: UpdateState.IDLE, ...fields });

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

function fakeNode(initial: Update) {
  let current: Row = { id: UPDATE, data: toBinary(UpdateSchema, initial) } as unknown as Row;
  let tellUpdate: ((c: RowChanges) => void) | undefined;
  const command = vi.fn<Remote["command"]>();
  const client = {
    key: new Uint8Array(32).fill(1),
    command,
    query: vi.fn(async () => new Uint8Array()),
    mirror(collection: string, onChange?: (c: RowChanges) => void) {
      if (collection === UPDATE && onChange) {
        tellUpdate = onChange;
        queueMicrotask(() => onChange({ upserted: [current], removed: [] }));
      }
      const rows = () => (collection === UPDATE ? [current] : []);
      return {
        collection,
        synced: true,
        live: true,
        error: undefined,
        get size() {
          return rows().length;
        },
        get: (id: string) => rows().find((r) => r.id === id),
        rows: () => rows()[Symbol.iterator](),
        copy: () => undefined,
        close: () => {
          if (collection === UPDATE && tellUpdate === onChange) tellUpdate = undefined;
        },
      } as unknown as Mirror;
    },
  } as unknown as Remote;
  const entry = {
    key: new Uint8Array(32).fill(2),
    mirror(collection: string) {
      return {
        collection,
        synced: true,
        live: true,
        error: undefined,
        size: 0,
        get: () => undefined,
        rows: () => [][Symbol.iterator](),
        copy: () => undefined,
        close: () => {},
      } as unknown as Mirror;
    },
  } as unknown as Remote;
  const node: NodeClient = {
    entry: {
      key: nodeKey,
      name: "box",
      endpoints: [],
      state: "connected",
      retries: 0,
      path: undefined,
      via: undefined,
    },
    client,
    latency: new Latency(),
  };
  const push = (next: Update) => {
    current = { id: UPDATE, data: toBinary(UpdateSchema, next) } as unknown as Row;
    tellUpdate?.({ upserted: [current], removed: [] });
  };
  return { node, entry, command, push };
}

async function mountNodesPage(initial: Update) {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const setup = fakeNode(initial);
  const container = document.body.appendChild(document.createElement("div"));
  const root = createRoot(container);
  await act(async () => {
    root.render(
      <SidebarProvider>
        <NodesPage
          node={setup.node}
          entry={setup.entry}
          entryKey={nodeKey}
          ownKey={ownKey}
          canRename={false}
        />
      </SidebarProvider>,
    );
  });
  return {
    ...setup,
    container,
    button: (label: string) =>
      Array.from(container.querySelectorAll("button")).find((el) => el.textContent === label),
    cleanup: async () => {
      await act(async () => root.unmount());
      container.remove();
    },
  };
}

it("shows an unconfirmed notice on install timeout and clears it once the Node reports progress", async () => {
  const page = await mountNodesPage(makeUpdate({ available: "1.1.0" }));
  try {
    page.command.mockRejectedValueOnce(new DOMException("deadline", "TimeoutError"));
    const btn = page.button(t("machine.updateTo", { version: "1.1.0" }));
    expect(btn).toBeDefined();
    await act(async () => {
      btn!.click();
    });
    expect(page.container.textContent).toContain(t("update.unconfirmed"));
    await act(async () => {
      page.push(makeUpdate({ available: "1.1.0", state: UpdateState.DOWNLOADING }));
    });
    expect(page.container.textContent).not.toContain(t("update.unconfirmed"));
  } finally {
    await page.cleanup();
  }
});

it("prefers explicit install failure over an unconfirmed notice", async () => {
  const page = await mountNodesPage(makeUpdate({ available: "1.1.0" }));
  try {
    page.command.mockRejectedValueOnce(new DOMException("deadline", "TimeoutError"));
    await act(async () => {
      page.button(t("machine.updateTo", { version: "1.1.0" }))!.click();
    });
    expect(page.container.textContent).toContain(t("update.unconfirmed"));

    const rejected = new Failure("unavailable", "denied");
    page.command.mockResolvedValueOnce({ accepted: false, code: "unavailable", message: "denied" });
    await act(async () => {
      page.button(t("machine.updateTo", { version: "1.1.0" }))!.click();
    });
    expect(page.container.textContent).toContain(updateError(rejected));
    expect(page.container.textContent).not.toContain(t("update.unconfirmed"));
  } finally {
    await page.cleanup();
  }
});

it("keeps the unconfirmed notice on retry until the Node reports a new state", async () => {
  const oldFailure = {
    version: "1.1.0",
    reason: UpdateFailureReason.CRASHED,
    detail: "crashed",
    failedMs: 1000n,
    refused: true,
  };
  const page = await mountNodesPage(
    makeUpdate({
      available: "1.1.0",
      availableRefused: true,
      availableSha256: "abc",
      state: UpdateState.ERROR,
      error: "1.1.0 did not pass its trial start: crashed",
      lastFailure: oldFailure,
    }),
  );
  try {
    page.command.mockRejectedValueOnce(new DOMException("deadline", "TimeoutError"));
    await act(async () => {
      page.button(t("update.retry"))!.click();
    });
    expect(page.container.textContent).toContain(t("update.unconfirmed"));

    await act(async () => {
      page.push(
        makeUpdate({
          available: "1.1.0",
          availableRefused: true,
          availableSha256: "abc",
          state: UpdateState.ERROR,
          error: "1.1.0 did not pass its trial start: crashed",
          lastFailure: { ...oldFailure, failedMs: 2000n },
        }),
      );
    });
    expect(page.container.textContent).not.toContain(t("update.unconfirmed"));
  } finally {
    await page.cleanup();
  }
});
