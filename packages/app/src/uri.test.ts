import { describe, expect, test } from "vitest";
import vectors from "../../../testdata/vectors/uri/uri.json";
import { formatLink, type Link, parseLink, parseTwin, parseUri, twinLink } from "./links.ts";
import { decodeId, encode, newId, sessionUri, UriError, uriNodeId, validId } from "./uri.ts";

function attempt<T>(read: () => T): { value?: T; error: string } {
  try {
    return { value: read(), error: "" };
  } catch (e) {
    if (!(e instanceof UriError)) throw e;
    return { error: e.code };
  }
}

// fields are what an invite or relay link was read as.
function fields(link: Extract<Link, { kind: "invite" | "relay" }>): Record<string, string> {
  if (link.kind === "relay") return { relay: link.relay };
  const { network: _n, id: _i, key: _k, ...rest } = link.invite;
  return Object.fromEntries(Object.entries(rest).filter(([, v]) => v !== undefined));
}

describe("link vectors", () => {
  for (const c of vectors.cases) {
    test(c.name, () => {
      const got = attempt(() => parseLink(c.uri));
      expect(got.error).toBe(c.error);
      const link = got.value;
      if (!link) return;
      expect(link.kind).toBe(c.kind);
      expect(formatLink(link)).toBe(c.canonical);
      expect(parseLink(formatLink(link))).toEqual(link);
      // Only a resource is one to parseUri.
      const uri = attempt(() => parseUri(c.uri));
      if (link.kind === "app") expect(uri.error).toBe("unsupported");
      else if (link.kind === "invite" || link.kind === "relay") {
        expect(fields(link)).toEqual(("fields" in c && c.fields) || {});
        expect(uri.error).toBe("unsupported");
      } else expect(uri.value).toEqual(link.uri);
      expect(parseTwin(twinLink("https://vandra.example/", formatLink(link)))).toEqual({
        link,
        page: "https://vandra.example",
      });
    });
  }
  for (const c of vectors.twins) {
    test(c.name, () => {
      const got = attempt(() => parseTwin(c.twin));
      expect(got.error).toBe(c.error);
      if (got.value) {
        expect(got.value.page).toBe(c.page);
        expect(formatLink(got.value.link)).toBe(c.canonical);
      }
    });
  }
});

test("an id's bytes read back", () => {
  const bytes = crypto.getRandomValues(new Uint8Array(32));
  expect(decodeId(encode(bytes))).toEqual(bytes);
});

test("new ids are distinct and in their only form", () => {
  const a = newId();
  expect(validId(a)).toBe(true);
  expect(newId()).not.toBe(a);
});

test("a Node's roster id names it in URIs", () => {
  expect(uriNodeId("ff".repeat(16))).toBe(`${"7".repeat(25)}4`);
  expect(validId(uriNodeId("0123456789abcdef0123456789abcdef"))).toBe(true);
});

test("a session is named by its Network and its Node's roster id", () => {
  const node = "0123456789abcdef0123456789abcdef";
  const session = newId();
  expect(parseUri(sessionUri(new Uint8Array(32), node, session))).toEqual({
    kind: "session",
    network: "a".repeat(52),
    node: uriNodeId(node),
    session,
  });
});
