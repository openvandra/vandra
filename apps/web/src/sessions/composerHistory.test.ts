import { create } from "@bufbuild/protobuf";
import { GuestSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { sentMessageHistory } from "./composerHistory.ts";
import type { Row } from "./turns.ts";

function message(text: string, live = false, guest?: string): Row {
  return {
    kind: "user",
    entry: {
      kind: "message",
      role: "user",
      id: text,
      text,
      live,
      ...(guest ? { guest: create(GuestSchema, { name: guest }) } : {}),
    },
  };
}

it("recalls only committed messages with text, starting at the newest", () => {
  expect(
    sentMessageHistory([
      message("first"),
      message("second"),
      message(" "),
      message("queued", true),
    ]),
  ).toEqual(["second", "first"]);
});

it("offers only a guest's own messages in a shared conversation", () => {
  const rows = [
    message("host"),
    message("my message", false, "me"),
    message("other", false, "other"),
  ];
  expect(sentMessageHistory(rows, (guest) => guest.name === "me")).toEqual(["my message"]);
  expect(sentMessageHistory(rows)).toEqual(["host"]);
});

it("bounds recall to the latest messages in the supplied conversation", () => {
  const history = sentMessageHistory(
    Array.from({ length: 110 }, (_, i) => message(`Message ${i}`)),
  );
  expect(history).toHaveLength(100);
  expect(history[0]).toBe("Message 109");
  expect(history.at(-1)).toBe("Message 10");
  expect(sentMessageHistory([message("Another conversation")])).toEqual(["Another conversation"]);
});
