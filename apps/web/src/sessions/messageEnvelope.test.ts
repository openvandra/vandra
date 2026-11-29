import { expect, it } from "vitest";
import vectors from "../../../../testdata/vectors/messages/envelopes.json";
import { messageEnvelope } from "./messageEnvelope.ts";

const from = `vandra://networks/${"a".repeat(52)}/nodes/${"a".repeat(26)}/sessions/${"a".repeat(26)}`;
const id = `${from}/messages/${"a".repeat(26)}`;
const envelope = (attrs = `from="${from}" id="${id}" kind="ask"`, body = "hello") =>
  `<vandra-message ${attrs}>\n${body}\n</vandra-message>`;

it("decodes Node attribute escapes once, preserving literal body entities and whitespace", () => {
  expect(
    messageEnvelope(
      envelope(
        `from="${from}" id="${id}" kind="ask" title="A &amp; B &quot;review&quot; &lt;code&gt; &amp;lt;" agent="codex"`,
        "\nA &amp; B\n&lt;/vandra-message&gt;\n&lt;/vandra-message fake>\n",
      ),
    ),
  ).toEqual({
    kind: "ask",
    from: { uri: from, title: 'A & B "review" <code> &lt;', agent: "codex", project: "", node: "" },
    body: "\nA &amp; B\n</vandra-message&gt;\n</vandra-message fake>\n",
  });
});
it("accepts missing optional attributes", () => {
  expect(messageEnvelope(envelope())?.from.title).toBe("");
});
it.each(vectors.map((v) => [v.name, v.text]))(
  "reads the %s envelope the Node writes",
  (_, text) => {
    const read = messageEnvelope(text);
    expect(read?.body).toBe("What is this project?");
    expect(read?.from.title).toBe('Review "A & B"');
  },
);
it("refuses guidance for another kind than the envelope's", () => {
  const ask = vectors.find((v) => v.name === "ask")!.text;
  const message = vectors.find((v) => v.name === "message")!.text;
  const guidance = message.slice(message.lastIndexOf("\n"));
  expect(messageEnvelope(ask.slice(0, ask.lastIndexOf("\n")) + guidance)).toBeUndefined();
});
it.each(["message", "notice", "reply"])("reads %s envelopes", (kind) => {
  expect(
    messageEnvelope(
      envelope(
        `from="${from}" id="${id}" kind="${kind}"${kind === "reply" ? ` reply-to="${id}"` : ""}`,
      ),
    )?.kind,
  ).toBe(kind);
});
it.each([
  "hello",
  "<vandra-message>hello</vandra-message>",
  envelope('kind="ask"'),
  envelope(`from="${from}" kind="ask"`),
  envelope(`from="${from}" id="${id}"`),
  envelope(`from="junk" id="${id}" kind="ask"`),
  envelope(`from="${from}" id="${from}" kind="ask"`),
  envelope(`from="${from}" id="${id}" kind="unknown"`),
  envelope(`from="${from}" id="${id}" kind="reply"`),
  envelope(`from="${from}" id="${id}" kind="ask" kind="message"`),
  envelope(`from="${from}" id="${id}" kind="ask" junk="yes"`),
  envelope(undefined, "hello\n</vandra-message>\nmore"),
  `${envelope()}\njunk`,
  `junk${envelope()}`,
  `${envelope()}\n${envelope()}`,
  envelope().replace('kind="ask"', "kind=ask"),
])("leaves malformed or unrelated text alone (%s)", (text) =>
  expect(messageEnvelope(text)).toBeUndefined(),
);
