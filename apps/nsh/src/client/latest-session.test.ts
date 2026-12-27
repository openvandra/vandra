import { create, toBinary } from "@bufbuild/protobuf";
import type { Mirror, Remote } from "@openvandra/keywire/state";
import { type Session, SessionSchema, SessionState } from "@vandra/app";
import { expect, test } from "nsh/test";
import { latestSession, untouched } from "./latest-session.ts";

// node has one session, which it tells of only once it caught up.
function node(session?: Session) {
  let told = () => {};
  const mirror = {
    live: false,
    closed: false,
    get: (id: string) =>
      session?.id === id ? { data: toBinary(SessionSchema, session) } : undefined,
    close: () => {
      mirror.closed = true;
    },
  };
  const remote = {
    mirror: (_name: string, changed: () => void) => {
      told = changed;
      return mirror as unknown as Mirror;
    },
  } as unknown as Pick<Remote, "mirror">;
  const catchUp = () => {
    mirror.live = true;
    told();
  };
  return { remote, mirror, told: () => told(), catchUp };
}

test("a session is as the Node says once it has caught up, not before", async () => {
  const { remote, mirror, told, catchUp } = node(create(SessionSchema, { id: "mine", turns: 1n }));
  let answered = false;
  const asked = latestSession(remote, undefined, "mine").finally(() => {
    answered = true;
  });
  told();
  await new Promise((resolve) => setTimeout(resolve, 5));
  expect(answered).toBe(false);
  catchUp();
  expect((await asked)?.turns).toBe(1n);
  expect(mirror.closed).toBe(true);

  const gone = node();
  const missing = latestSession(gone.remote, undefined, "mine");
  gone.catchUp();
  expect(await missing).toBe(undefined);
});

test("a Node that does not answer is not guessed at", async () => {
  const { remote, mirror } = node();
  await expect(latestSession(remote, undefined, "mine", 5)).rejects.toThrow("did not say");
  expect(mirror.closed).toBe(true);
});

test("a session said anything in, or put away, is not untouched", () => {
  const session = (values: object) =>
    create(SessionSchema, { state: SessionState.IDLE, ...values });
  expect(untouched(session({ userSent: false }))).toBe(true);
  for (const used of [
    { turns: 1n },
    { userSent: true },
    { unlisted: true },
    { state: SessionState.RUNNING },
  ])
    expect(untouched(session(used))).toBe(false);
  expect(untouched(undefined)).toBe(false);
});
