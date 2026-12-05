import { expect, test } from "vitest";
import { type MdNode, maskRefs } from "./refMarkdown.ts";
import { linkUris } from "./uriLinks.ts";

const uri = `vandra://networks/${"a".repeat(52)}/nodes/${"b".repeat(25)}a/sessions/${"c".repeat(25)}a`;
const link = { type: "link", url: uri, title: null, children: [] };
const linked = (...children: MdNode[]) => {
  const tree: MdNode = { type: "root", children: [{ type: "paragraph", children }] };
  linkUris(tree);
  return tree.children?.[0]?.children;
};

test("a bare link in text is a link", () => {
  expect(linked({ type: "text", value: `会话：${uri}，看看` })).toEqual([
    { type: "text", value: "会话：" },
    link,
    { type: "text", value: "，看看" },
  ]);
});

test("a code span that is only a link is a link; any other stays code", () => {
  expect(linked({ type: "inlineCode", value: uri })).toEqual([link]);
  const other = { type: "inlineCode", value: `see ${uri}` };
  expect(linked(other)).toEqual([other]);
  const block: MdNode = { type: "root", children: [{ type: "code", value: uri }] };
  linkUris(block);
  expect(block.children).toEqual([{ type: "code", value: uri }]);
});

test("a link that does not parse, or is in a link already, stays as written", () => {
  const bad = { type: "text", value: `${uri.slice(0, -1)} and vandra://networks/x` };
  expect(linked(bad)).toEqual([bad]);
  const relay = {
    type: "text",
    value: `vandra://relays/relay.example:8443 and ${uri.split("/nodes")[0]}/invites/${"d".repeat(25)}a#key=z`,
  };
  expect(linked(relay)).toEqual([relay]);
  expect(linked({ type: "text", value: `${uri}/。` })).toEqual([
    link,
    { type: "text", value: "。" },
  ]);
  const inLink = { type: "link", url: "https://x", children: [{ type: "text", value: uri }] };
  expect(linked(inLink)).toEqual([inLink]);
});

test("while streaming, a link's end waits until it is whole", () => {
  expect(maskRefs(`see \`${uri.slice(0, 60)}`, "n", true).text).toBe("see ");
  expect(maskRefs(`see ${uri}`, "n", true).text).toBe("see ");
  expect(maskRefs(`see \`${uri}\``, "n", true).text).toBe(`see \`${uri}\``);
  expect(maskRefs(`see ${uri}`, "n", false).text).toBe(`see ${uri}`);
});
