import { create } from "@bufbuild/protobuf";
import {
  type ProviderSignInEvent,
  ProviderSignInEventSchema,
  type ProviderSignInFollow,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { providerSignIn, type SignInState } from "./provider-sign-in.ts";

function fixture(url = "https://example.org/login") {
  let ended = 0;
  const replies: string[] = [];
  const states: SignInState[] = [];
  let complete!: (event: ProviderSignInEvent | null) => void;
  const done = new Promise<ProviderSignInEvent | null>((resolve) => {
    complete = resolve;
  });
  let challenged = false;
  const follow: ProviderSignInFollow = {
    async next() {
      if (challenged) return done;
      challenged = true;
      return create(ProviderSignInEventSchema, { event: { case: "challenge", value: { url } } });
    },
    async reply(code) {
      replies.push(code);
    },
    end() {
      ended++;
    },
  };
  let ready!: () => void;
  const challenge = new Promise<void>((resolve) => {
    ready = resolve;
  });
  const flow = providerSignIn(
    async () => follow,
    (state) => {
      states.push(state);
      if (state.phase === "challenge") ready();
    },
  );
  return { flow, challenge, complete, replies, states, ended: () => ended };
}

test("local account sign-in sends one bounded reply and waits for the Node", async () => {
  const f = fixture();
  const run = f.flow.start();
  await f.challenge;
  await f.flow.submit("界".repeat(1400));
  await f.flow.submit("  synthetic  ");
  await f.flow.submit("duplicate");
  expect(f.replies).toEqual(["synthetic"]);
  expect(f.states.at(-1)?.phase).toBe("submitting");
  f.complete(
    create(ProviderSignInEventSchema, { event: { case: "done", value: { signedIn: true } } }),
  );
  await run;
  expect(f.states.at(-1)?.phase).toBe("idle");
});

test("local account sign-in cancels during open and ignores late events", async () => {
  const f = fixture();
  const opening = f.flow.start();
  f.flow.cancel();
  await opening;
  expect(f.ended()).toBe(1);
  const run = f.flow.start();
  await f.challenge;
  f.flow.cancel();
  f.complete(null);
  await run;
  expect(f.ended()).toBe(2);
  expect(f.states.at(-1)?.phase).toBe("idle");
});

test("local account sign-in rejects unsafe links and unexpected disconnects", async () => {
  const bad = fixture("http://example.org/login");
  await bad.flow.start();
  expect(bad.states.at(-1)?.phase).toBe("failed");
  const f = fixture();
  f.complete(null);
  await f.flow.start();
  expect(f.states.at(-1)?.phase).toBe("failed");
});
