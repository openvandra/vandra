import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote } from "@openvandra/keywire/state";
import {
  HISTORY,
  PastSessionSchema,
  SearchHitSchema,
  SearchResultsSchema,
  SearchSchema,
  SessionSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { MachineSearch } from "./machine-search.ts";
import { foundMessages, searchFailure } from "./message-search.ts";
import { toldMirror, toldOn } from "./told-mirror.ts";

const here = "a".repeat(64);
const other = "b".repeat(64);

// fake is a machine's Node: its agents' history, and its answer to a search.
function fake(answer: (text: string) => Promise<Uint8Array>) {
  const opened: string[] = [];
  let open = 0;
  const remote = {
    mirror(...asked: Parameters<Remote["mirror"]>) {
      opened.push(asked[0]);
      open++;
      const mirror = toldMirror([
        {
          id: "claude:past",
          data: toBinary(
            PastSessionSchema,
            create(PastSessionSchema, { id: "claude:past", title: "Older work", cwd: "/work" }),
          ),
        },
      ]).open(...asked);
      mirror.close = () => {
        open--;
      };
      return mirror;
    },
    ...answering((_, args) => answer(fromBinary(SearchSchema, args).text)),
  } as unknown as Remote;
  return { remote, opened, open: () => open };
}

const hits = (native: string) =>
  toBinary(
    SearchResultsSchema,
    create(SearchResultsSchema, {
      hits: [
        create(SearchHitSchema, { agent: "claude", native, atMs: 1n, match: "build", matches: 2 }),
      ],
    }),
  );

test("a search asks every machine its own Node and mirrors history only while held", async () => {
  const asked: string[] = [];
  const a = fake(async (text) => {
    asked.push(`here:${text}`);
    return hits("past");
  });
  const b = fake(async (text) => {
    asked.push(`other:${text}`);
    throw new Failure("unavailable", "no index");
  });
  const search = new MachineSearch();
  search.sync([here, other], (key) => (key === here ? a.remote : b.remote));
  expect(a.open() + b.open()).toBe(0);
  const release = search.hold();
  await toldOn();
  expect([a.opened, b.opened]).toEqual([[HISTORY], [HISTORY]]);
  expect(search.history.get(here)?.map((p) => p.id)).toEqual(["claude:past"]);

  const answers = await search.ask([here, other], "build");
  expect(asked).toEqual(["here:build", "other:build"]);
  const found = foundMessages(
    "build",
    answers,
    [
      {
        key: here,
        name: "linux-box",
        sessions: [create(SessionSchema, { id: "s1", title: "Build notes" })],
        history: search.history.get(here),
      },
      { key: other, name: "mac-box", sessions: [], history: search.history.get(other) },
    ],
    "Untitled conversation",
  );
  // Here's answer comes first, its hit opening the agent's own session, then
  // the titles alone; the machine that failed leaves the search partial.
  expect(found.rows.map((r) => [r.node === here, r.title, r.open])).toEqual([
    [true, "Older work", { past: "claude:past" }],
    [true, "Build notes", { session: "s1" }],
  ]);
  expect(found.partial).toBe(true);
  expect(found.error).toBe(undefined);

  release();
  expect(a.open() + b.open()).toBe(0);
  expect(search.history.size).toBe(0);
});

test("only when every machine fails does the search fail, with the first one's reason", async () => {
  const search = new MachineSearch();
  const failing = fake(async () => {
    throw new Failure("unavailable", "no index");
  });
  search.sync([here], () => failing.remote);
  const found = foundMessages("x", await search.ask([here], "x"), [], "Untitled");
  const words = { unavailable: "No index", failed: "Search failed: {error}" };
  expect(searchFailure(found.error, words)).toBe("No index");
  expect(searchFailure(new Error("timed out"), words)).toBe("Search failed: timed out");
});
