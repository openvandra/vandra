import { create } from "@bufbuild/protobuf";
import { RequestSchema, SessionSchema, SessionState, TurnStatus } from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  type NoticeNode,
  NoticePermission,
  Notices,
  noticeBody,
  noticePlace,
  noticeTrouble,
  type Permission,
  PressedNotice,
} from "./notices.ts";

const running = (id: string) =>
  create(SessionSchema, { id, title: id, state: SessionState.RUNNING });
const done = (id: string) =>
  create(SessionSchema, {
    id,
    title: id,
    state: SessionState.IDLE,
    lastTurn: { status: TurnStatus.COMPLETED },
  });
const ask = (id: string, sessionId: string) =>
  create(RequestSchema, {
    id,
    sessionId,
    createdMs: 100_000n,
    kind: { case: "permission", value: { title: "run it" } },
  });
const node = (
  key: string,
  sessions: NoticeNode["sessions"],
  requests: NoticeNode["requests"] = [],
): NoticeNode => ({ key, sessions, requests });

function watched() {
  const shown: string[] = [];
  const notices = new Notices(
    "net",
    {
      requestPermission: async () => "granted",
      show: async ({ id, body }) => {
        shown.push(`${id} ${body}`);
      },
    },
    ({ session, what }) => ({ title: session.title, body: what }),
    0,
  );
  return { notices, shown };
}

test("what ends on any Node is told once, but not of the conversation before the reader", () => {
  const { notices, shown } = watched();
  notices.update([node("a", [running("one"), running("two")]), node("b", [running("one")])]);
  const ended = [node("a", [done("one"), done("two")]), node("b", [done("one")])];
  notices.update(ended, { node: "a", session: "one" });
  notices.update(ended);
  expect(shown).toEqual(["net/a/two done", "net/b/one done"]);
  expect(noticePlace(shown[1]!.split(" ")[0]!)).toEqual({
    network: "net",
    node: "b",
    session: "one",
  });
  // One of an earlier version does not say its Network.
  expect(noticePlace("b/one")).toBeUndefined();
});

test("nothing is told of what was there first, nor again after a reconnection", () => {
  const { notices, shown } = watched();
  const now = [node("a", [done("old"), running("one")], [ask("r", "one")])];
  notices.update([node("a", [])]);
  notices.update(now);
  expect(shown).toEqual(["net/a/one permission"]);
  notices.update([node("a", [])]);
  notices.update(now);
  notices.update([]);
  notices.update(now);
  expect(shown).toHaveLength(1);
});

test("what ended or was asked for while its Node was away is told once it is back", () => {
  const { notices, shown } = watched();
  notices.update([node("a", [running("one"), running("two")]), node("b", [running("one")])]);
  // Changing Nodes empties the one's lists and drops the other from the list.
  notices.update([node("a", [])]);
  notices.update([node("a", [running("two")])]);
  notices.update([node("a", [done("one"), running("two")]), node("b", [done("one")])]);
  expect(shown).toEqual(["net/a/one done", "net/b/one done"]);
  // A request may come before the conversation it is about.
  notices.update([node("c", [], [ask("r", "new")])]);
  notices.update([node("c", [running("new")], [ask("r", "new")])]);
  notices.update([node("c", [running("new")], [ask("r", "new")])]);
  expect(shown.slice(2)).toEqual(["net/c/new permission"]);
});

test("of conversations and Nodes that are gone only what still ran is kept, and not without end", () => {
  const { notices, shown } = watched();
  const many = (state: typeof done, n: number) =>
    Array.from({ length: n }, (_, i) => state(`s${i}`));
  notices.update([node("a", many(done, 1000)), node("b", many(done, 1000))]);
  expect(notices.kept).toBe(2000);
  notices.update([node("a", [running("one")])]);
  expect(notices.kept).toBe(1);
  notices.update([node("a", many(running, 1000))]);
  notices.update([node("a", [])]);
  expect(notices.kept).toBe(256);
  for (let i = 0; i < 100; i++) notices.update([node(`gone${i}`, [running("one")])]);
  notices.update([]);
  expect(notices.kept).toBe(64);
  // The one that went last is still told of.
  notices.update([node("gone99", [done("one")])]);
  expect(shown).toEqual(["net/gone99/one done"]);
});

test("a notification carries no command and no error, only the tool's name", () => {
  const session = running("one");
  const body = (what: "permission" | "failed", tool?: string) =>
    noticeBody({ session, what, detail: "curl -H secret", tool }, (key) => key);
  expect(body("permission", "Bash")).toBe("permission: Bash");
  expect(body("permission")).toBe("permission");
  expect(body("permission", "curl -H secret")).toBe("permission");
  expect(body("failed")).toBe("failed");
});

test("a press waits for the client, the last one counts, and one opens at a time", async () => {
  const pressed = new PressedNotice();
  const client = { settled: false };
  const opened: string[] = [];
  let finish = () => {};
  const open = async ({ session }: { session: string }) => {
    opened.push(session);
    await new Promise<void>((resolve) => {
      finish = resolve;
    });
    opened.push(`${session} open`);
  };
  pressed.press({ network: "net", node: "a", session: "one" });
  pressed.press({ network: "net", node: "b", session: "two" });
  await pressed.settle(client, open);
  expect(opened).toEqual([]);
  client.settled = true;
  const first = pressed.settle(client, open);
  pressed.press({ network: "net", node: "a", session: "three" });
  await pressed.settle(client, open);
  expect(opened).toEqual(["two"]);
  finish();
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(opened).toEqual(["two", "two open", "three"]);
  finish();
  await first;
  await pressed.settle(client, open);
  expect(opened).toHaveLength(4);
});

test("a press is given up once the reader goes elsewhere, or when it took too long", async () => {
  let now = 0;
  const pressed = new PressedNotice(() => now);
  const client = { settled: false };
  const place = { network: "net", node: "a", session: "one" };
  const opened: string[] = [];
  let finish = () => {};
  const open = async ({ session }: { session: string }, wanted: () => boolean) => {
    await new Promise<void>((resolve) => {
      finish = resolve;
    });
    if (wanted()) opened.push(session);
  };
  const settled = async (before: () => void) => {
    client.settled = true;
    const done = pressed.settle(client, open);
    before();
    finish();
    await done;
    client.settled = false;
  };
  pressed.press(place);
  pressed.moved();
  await settled(() => {});
  pressed.press(place);
  now += 30_000;
  await settled(() => {});
  // Under way already.
  pressed.press(place);
  await settled(() => pressed.moved());
  pressed.press(place);
  await settled(() => {
    now += 30_000;
  });
  expect(opened).toEqual([]);
  // Of the reader's own ways the later one counts.
  const before = pressed.moved();
  const wanted = pressed.moved();
  expect(before()).toBe(false);
  // A press after it began is the later wish.
  expect(wanted()).toBe(true);
  pressed.press(place);
  expect(wanted()).toBe(false);
  now += 29_000;
  await settled(() => {});
  expect(opened).toEqual(["one"]);
});

test("the permission is asked for once ever, whatever the answer was", async () => {
  for (const answer of ["granted", "denied", "default"] as Permission[]) {
    let kept: string | null = null;
    let asks = 0;
    const open = () =>
      new NoticePermission(
        {
          requestPermission: async () => {
            asks++;
            return answer;
          },
        },
        {
          read: async () => kept,
          write: async (value) => {
            kept = value;
          },
        },
      );
    const first = open();
    await Promise.all([first.ask(), first.ask()]);
    await open().ask();
    expect(asks).toBe(1);
  }
});

test("a question that failed does not count as asked", async () => {
  let kept: string | null = null;
  let asks = 0;
  const permission = new NoticePermission(
    {
      requestPermission: async () => {
        if (asks++ === 0) throw new Error("Synthetic failure");
        return "granted";
      },
    },
    {
      read: async () => kept,
      write: async (value) => {
        kept = value;
      },
    },
  );
  await expect(permission.ask()).rejects.toThrow("Synthetic failure");
  expect(await permission.asked()).toBe(false);
  await permission.ask();
  await permission.ask();
  expect(asks).toBe(2);
  expect(await permission.asked()).toBe(true);
});

test("the settings speak only of a permission that is missing", () => {
  expect(noticeTrouble("default", false)).toBeUndefined();
  expect(noticeTrouble("granted", true)).toBeUndefined();
  expect(noticeTrouble("denied", true)).toBe("off");
  expect(noticeTrouble("default", true)).toBe("unavailable");
});
