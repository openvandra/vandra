import { expect, it } from "vitest";
import { retryMessage } from "./retryMessage.ts";

it("reads the Node's resume of a failed turn, and nothing else", () => {
  expect(
    retryMessage(
      '<vandra-retry attempt="2" of="3">Your last turn stopped: 503 &lt;html&gt; &amp; more\nGo on.</vandra-retry>',
    ),
  ).toEqual({ attempt: 2, of: 3, text: "Your last turn stopped: 503 <html> & more\nGo on." });
  expect(retryMessage('say <vandra-retry attempt="1" of="3">x</vandra-retry>')).toBeUndefined();
  expect(retryMessage("hello")).toBeUndefined();
});
