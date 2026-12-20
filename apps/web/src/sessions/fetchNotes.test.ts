import { create, toBinary } from "@bufbuild/protobuf";
import { ReadReleaseNotesSchema, ReleaseNotesSchema } from "@vandra/app";
import { afterEach, expect, it, vi } from "vitest";
import { changelog, releaseNotes } from "./fetchNotes.ts";

afterEach(() => vi.unstubAllGlobals());

const notes = (body: string) => toBinary(ReleaseNotesSchema, create(ReleaseNotesSchema, { body }));

it("shares a Node query and keeps notes across offline restarts", async () => {
  let stored: string | null = null;
  vi.stubGlobal("localStorage", {
    getItem: () => stored,
    setItem: (_: string, value: string) => {
      stored = value;
    },
  });
  const client = { query: vi.fn().mockResolvedValue(notes("## Changes")) };
  expect(await Promise.all([releaseNotes("1.2.3", client), releaseNotes("1.2.3", client)])).toEqual(
    ["## Changes", "## Changes"],
  );
  expect(client.query).toHaveBeenCalledTimes(1);
  expect(client.query).toHaveBeenCalledWith(
    "node.releaseNotes",
    toBinary(ReadReleaseNotesSchema, create(ReadReleaseNotesSchema, { tag: "v1.2.3" })),
  );
  vi.resetModules();
  const restarted = await import("./fetchNotes.ts");
  expect(await restarted.releaseNotes("v1.2.3")).toBe("## Changes");
  expect(await restarted.releaseNotes("1.2.4")).toBe("");
});

it("retries missing notes and failed queries without requiring storage", async () => {
  vi.stubGlobal("localStorage", undefined);
  const client = {
    query: vi
      .fn()
      .mockResolvedValueOnce(notes(""))
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(notes("Published")),
  };
  expect(await releaseNotes("1.0.0", client)).toBe("");
  await expect(releaseNotes("1.0.0", client)).rejects.toThrow();
  expect(await releaseNotes("1.0.0", client)).toBe("Published");
});

it("omits the release download table but keeps changes and other tables", () => {
  const changes = "## Changes\n\n- [Details](https://example.test)";
  const table = "| | |\n|---|---|\n| Before | After |";
  const assets =
    "| | |\n|---|---|\n| Mac | `Vandra.dmg` |\n| Linux | `vandra-linux-amd64.tar.gz` |";
  const body = [changes, assets, table].join("\n\n");
  expect(changelog(body)).toBe([changes, table].join("\n\n"));
  expect(changelog(body.replaceAll("\n", "\r\n"))).not.toContain("Vandra.dmg");
  expect(changelog([changes, assets].join("\n\n"))).toBe(changes);
});
