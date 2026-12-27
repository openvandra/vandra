import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import { BrowserActSchema, BrowserScreenSchema, BrowserTabSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { installFakeClock } from "./blackhole-remote.ts";
import { NativeBrowser } from "./browser.ts";
import { COMMAND_TIMEOUT_MS } from "./timeout.ts";

function fixture(channel?: () => unknown) {
  let changed = () => {};
  let channels = 0;
  let rows: { data: Uint8Array }[] = [];
  const calls: { name: string; data: Uint8Array }[] = [];
  let reply: (data: Uint8Array) => void = () => {};
  const remote = {
    mirror: (_: string, fn: () => void) => {
      changed = fn;
      return { rows: () => rows, close: () => {} };
    },
    openChannel: () => {
      channels++;
      if (channel) return Promise.resolve(channel());
      return new Promise(() => {});
    },
    ...answering((name, data) => {
      calls.push({ name, data });
      return new Promise<Uint8Array>((resolve) => {
        reply = resolve;
      });
    }),
  } as unknown as Remote;
  const client = new NativeBrowser();
  client.attach(remote);
  client.select(true);
  return {
    client,
    calls,
    channels: () => channels,
    answer: (data = new Uint8Array()) => reply(data),
    publish: (url: string, canBack = false, ids = ["node-tab"]) => {
      rows = ids.map((id) => ({
        data: toBinary(
          BrowserTabSchema,
          create(BrowserTabSchema, { id, url, title: "Synthetic", canBack }),
        ),
      }));
      changed();
    },
  };
}

for (const stop of ["cancel", "timeout", "file cancellation", "unconfirmed delivery"]) {
  test(`media ${stop} after dispatch keeps the same request locked even on reopening`, async () => {
    const clock = installFakeClock();
    let sends = 0;
    const f = fixture(() => {
      let first = true;
      return {
        async recv() {
          if (!first) return new Promise(() => {});
          first = false;
          return toBinary(
            BrowserScreenSchema,
            create(BrowserScreenSchema, {
              kind: { case: "media", value: { ask: "ask", askAudio: true } },
            }),
          );
        },
        send() {
          sends++;
          if (stop === "unconfirmed delivery") return Promise.resolve();
          return new Promise(() => {});
        },
        abandon() {},
      };
    });
    try {
      f.publish("https://example.test");
      await clock.advance(0);
      const controller = new AbortController();
      const source =
        stop === "file cancellation"
          ? new File([new Uint8Array(32)], "sample.wav", { type: "audio/wav" })
          : "device";
      const answer = f.client.answerMedia(source, undefined, controller.signal).catch((e) => e);
      await clock.advance(0);
      expect(sends).toBe(1);
      if (stop === "cancel" || stop === "file cancellation") controller.abort();
      else await clock.advance(COMMAND_TIMEOUT_MS);
      expect((await answer) instanceof Uncertain).toBe(true);
      f.client.select(false);
      f.client.select(true);
      await clock.advance(0);
      expect(f.client.snapshot.media?.request.ask).toBe("ask");
      const repeat = f.client.answerMedia().catch((e) => e);
      await clock.advance(COMMAND_TIMEOUT_MS);
      expect((await repeat) instanceof Error).toBe(true);
      expect(sends).toBe(1);
    } finally {
      f.client.attach();
      clock.restore();
    }
  });
}

test("browser navigation publishes only mirrored state and sends one intent per action", async () => {
  const f = fixture();
  f.publish("http://127.0.0.1:18080/first");
  const promise = f.client.navigate("node-tab", "http://127.0.0.1:18080/second", "address");
  f.client.layout({
    tabs: [
      {
        id: "node-tab",
        pages: [{ title: "Second", url: "http://127.0.0.1:18080/second" }],
        index: 0,
      },
    ],
    active: "node-tab",
  });
  expect(f.calls.length).toBe(1);
  expect(fromBinary(BrowserActSchema, f.calls[0].data).kind).toEqual({
    case: "navigate",
    value: "http://127.0.0.1:18080/second",
  });
  expect(f.client.snapshot.tabs[0].pages[0].url).toBe("http://127.0.0.1:18080/first");
  f.answer();
  await promise;
  expect(f.client.snapshot.tabs[0].pages[0].url).toBe("http://127.0.0.1:18080/first");
  f.publish("http://127.0.0.1:18080/second", true);
  const back = f.client.navigate("node-tab", "http://127.0.0.1:18080/second", "back");
  expect(fromBinary(BrowserActSchema, f.calls[1].data).kind).toEqual({ case: "go", value: -1 });
  f.answer();
  await back;
  const reload = f.client.reload("node-tab");
  expect(fromBinary(BrowserActSchema, f.calls[2].data).kind.case).toBe("reload");
  f.answer();
  await reload;
  f.client.attach();
});
test("draft opens are bounded, reject unsafe addresses and suppress duplicate submissions", async () => {
  const f = fixture();
  f.client.newTab();
  const id = f.client.snapshot.active!;
  await f.client.navigate(id, "file:///tmp/synthetic", "address");
  expect(f.calls.length).toBe(0);
  const open = f.client.navigate(id, "http://127.0.0.1:18080/", "address");
  await f.client.navigate(id, "http://127.0.0.1:18080/", "address");
  expect(f.calls.length).toBe(1);
  expect(f.client.snapshot.tabs[0].pages[0].url).toBe("");
  f.publish("http://127.0.0.1:18080/");
  f.answer(toBinary(BrowserTabSchema, create(BrowserTabSchema, { id: "node-tab" })));
  await open;
  expect(f.client.snapshot.tabs.length).toBe(1);
  expect(f.client.snapshot.active).toBe(id);
  for (let i = 0; i < 20; i++) f.client.newTab();
  expect(f.client.snapshot.tabs.length).toBe(16);
  f.client.attach();
});

test("lost browser-open responses block duplicate creation", async () => {
  let calls = 0;
  const client = new NativeBrowser();
  client.attach({
    mirror: () => ({ rows: () => [], close: () => {} }),
    ...answering(async () => {
      calls++;
      throw new Error("synthetic lost response");
    }),
  } as unknown as Remote);
  client.newTab();
  const id = client.snapshot.active!;
  await client.navigate(id, "http://127.0.0.1:18080/", "address");
  await client.navigate(id, "http://127.0.0.1:18080/", "address");
  expect(calls).toBe(1);
  expect(client.snapshot.tabs[0].pages[0].url).toBe("");
  client.attach();
});

test("hidden browser pages end their frame channels and discard late opens", async () => {
  let changed = () => {};
  let resolve: (channel: unknown) => void = () => {};
  let ended = 0;
  const client = new NativeBrowser();
  client.attach({
    mirror: (_: string, fn: () => void) => {
      changed = fn;
      return {
        rows: () => [
          {
            data: toBinary(
              BrowserTabSchema,
              create(BrowserTabSchema, { id: "synthetic", url: "http://127.0.0.1:18080/" }),
            ),
          },
        ],
        close: () => {},
      };
    },
    openChannel: () =>
      new Promise((r) => {
        resolve = r;
      }),
  } as unknown as Remote);
  client.select(true);
  changed();
  client.select(false);
  resolve({
    recv: async () => null,
    send: async () => {},
    abandon: () => {
      ended++;
    },
  });
  await new Promise((r) => setTimeout(r, 0));
  expect(ended).toBeGreaterThan(0);
  expect(client.snapshot.tabs[0].remote).toBeUndefined();
  client.attach();
});

test("lost browser opens are abandoned explicitly without replay or inferred success", async () => {
  let opens = 0;
  const client = new NativeBrowser();
  client.attach({
    mirror: () => ({ rows: () => [], close: () => {} }),
    ...answering(async () => {
      opens++;
      throw new Error("Lost response");
    }),
  } as unknown as Remote);
  client.select(true);
  client.newTab();
  const id = client.snapshot.active!;
  await client.navigate(id, "http://127.0.0.1:18080/", "address");
  await client.navigate(id, "http://127.0.0.1:18080/", "address");
  expect(opens).toBe(1);
  expect(client.snapshot.uncertain).toEqual([id]);
  client.adoptCurrentTabs();
  expect(client.snapshot.uncertain).toEqual([]);
  expect(client.snapshot.tabs).toEqual([]);
  expect(opens).toBe(1);
});

test("active tab shared by a pane does not consume the second stream slot", async () => {
  const f = fixture();
  f.publish("http://127.0.0.1:18080/", false, ["a", "b"]);
  f.client.layout({
    tabs: f.client.snapshot.tabs.map((tab) => ({ ...tab, pages: [...tab.pages] })),
    active: "a",
    panes: [
      { id: "left", active: "a" },
      { id: "right", active: "b" },
    ],
  });
  await Promise.resolve();
  expect(f.channels()).toBe(2);
  f.client.attach();
});

test("a new document can reuse a media request ID after the Node clears the old ask", async () => {
  const clock = installFakeClock();
  let deliver!: (data: Uint8Array) => void;
  let sends = 0;
  const f = fixture(() => ({
    recv: () =>
      new Promise<Uint8Array>((resolve) => {
        deliver = resolve;
      }),
    async send() {
      sends++;
    },
    abandon() {},
  }));
  const media = async (ask: string) => {
    deliver(
      toBinary(
        BrowserScreenSchema,
        create(BrowserScreenSchema, {
          kind: { case: "media", value: { ask, askAudio: !!ask } },
        }),
      ),
    );
    await clock.advance(0);
  };
  try {
    f.publish("https://example.test");
    await clock.advance(0);
    for (let i = 1; i <= 2; i++) {
      await media("1");
      const answer = f.client.answerMedia().catch((cause) => cause);
      await clock.advance(0);
      expect(sends).toBe(i);
      await media("");
      expect(await answer).toBeUndefined();
    }
  } finally {
    f.client.attach();
    clock.restore();
  }
});

test("the idle media frame of another pane cannot confirm a permission answer", async () => {
  const clock = installFakeClock();
  const deliver: ((data: Uint8Array) => void)[] = [];
  const f = fixture(() => {
    const i = deliver.length;
    deliver.push(() => {});
    return {
      recv: () =>
        new Promise<Uint8Array>((resolve) => {
          deliver[i] = resolve;
        }),
      async send() {},
      abandon() {},
    };
  });
  const media = async (i: number, ask: string) => {
    deliver[i]!(
      toBinary(
        BrowserScreenSchema,
        create(BrowserScreenSchema, {
          kind: { case: "media", value: { ask, askAudio: !!ask } },
        }),
      ),
    );
    await clock.advance(0);
  };
  try {
    f.publish("https://example.test", false, ["a", "b"]);
    f.client.layout({
      tabs: f.client.snapshot.tabs.map((tab) => ({ ...tab, pages: [...tab.pages] })),
      active: "a",
      panes: [
        { id: "left", active: "a" },
        { id: "right", active: "b" },
      ],
    });
    await clock.advance(0);
    await media(0, "1");
    let settled = false;
    const answer = f.client.answerMedia("device").then(() => {
      settled = true;
    });
    await clock.advance(0);
    await media(1, "");
    expect(settled).toBe(false);
    await media(0, "");
    await answer;
  } finally {
    f.client.attach();
    clock.restore();
  }
});

for (const notify of [true, false]) {
  test(`a synced browser mirror clears tabs and media on denial ${notify ? "with" : "without"} a change callback`, async () => {
    const client = new NativeBrowser();
    let change = () => {};
    let closed = 0;
    let ended = 0;
    let mediaSent = false;
    const data = toBinary(
      BrowserTabSchema,
      create(BrowserTabSchema, {
        id: "a",
        url: "https://example.test",
        title: "Private tab",
      }),
    );
    const mirror = {
      synced: true,
      error: undefined as Error | undefined,
      rows: () => [{ data }],
      close: () => {
        closed++;
      },
    };
    client.attach({
      mirror: (_: string, changed: () => void) => {
        change = changed;
        return mirror;
      },
      openChannel: async () => ({
        async recv() {
          if (mediaSent) return new Promise(() => {});
          mediaSent = true;
          return toBinary(
            BrowserScreenSchema,
            create(BrowserScreenSchema, {
              kind: { case: "media", value: { ask: "1", askAudio: true } },
            }),
          );
        },
        abandon() {
          ended++;
        },
      }),
    } as unknown as Remote);
    try {
      client.select(true);
      change();
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(client.snapshot.tabs).toHaveLength(1);
      expect(client.snapshot.media?.request.ask).toBe("1");
      mirror.error = new Failure("forbidden", "Access ended");
      if (notify) change();
      else await new Promise((resolve) => setTimeout(resolve, 250));
      expect(client.snapshot.tabs).toHaveLength(0);
      expect(client.snapshot.active).toBeNull();
      expect(client.snapshot.media).toBeUndefined();
      expect(closed).toBe(1);
      expect(ended).toBe(1);
      mirror.error = undefined;
      change();
      expect(client.snapshot.tabs).toHaveLength(0);
    } finally {
      client.attach();
    }
  });
}
