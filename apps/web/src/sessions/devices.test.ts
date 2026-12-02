import { create } from "@bufbuild/protobuf";
import { DeviceSchema, encode, formatInvite, twinLink } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  byDevice,
  deviceKind,
  deviceName,
  lanUrls,
  linkHost,
  phoneLinks,
  sameOrigin,
  scannable,
} from "./devices.ts";

const device = (key: string, pairedMs = 1n, app = false) =>
  create(DeviceSchema, { key, pairedMs, app });

describe("byDevice", () => {
  it("handles an empty collection", () => expect(byDevice([])).toEqual([]));
  it("puts the app first, then pairing time and key without changing the mirror", () => {
    const rows = [device("bb"), device("aa"), device("cc", 0n), device("dd", 2n, true)];
    expect(byDevice(rows).map((d) => d.key)).toEqual(["dd", "cc", "aa", "bb"]);
    expect(rows.map((d) => d.key)).toEqual(["bb", "aa", "cc", "dd"]);
  });
});

describe("scannable", () => {
  it("prefers HTTPS over LAN HTTP", () => {
    expect(
      scannable([
        "http://192.168.1.20/#/networks/a",
        "http://example-mac.local:7878/#/networks/a",
        "https://node.example/#/networks/a",
      ]),
    ).toBe("https://node.example/#/networks/a");
  });

  it("passes over an HTTPS page that could not dial its Node at plain HTTP", () => {
    const bytes = (b: number, n = 32) => encode(new Uint8Array(n).fill(b));
    const invite = (at: string) =>
      formatInvite({ network: bytes(1), id: bytes(3, 16), key: bytes(2), at });
    const lan = twinLink("http://192.168.1.20:7878", invite("http://192.168.1.20:7878"));
    const web = (at: string) => twinLink("https://app.example", invite(at));
    expect(scannable([web("http://192.168.1.20:7878"), lan])).toBe(lan);
    expect(scannable([lan, web("https://node.example")])).toBe(web("https://node.example"));
  });

  it("prefers a .local HTTP name over IP addresses", () => {
    const link = "http://example-mac.local:7878/#/networks/a";
    expect(
      scannable(["http://192.168.1.20/#/networks/a", link, "http://10.0.0.2/#/networks/a"]),
    ).toBe(link);
  });

  it("recognizes uppercase .local names", () => {
    const link = "http://EXAMPLE-MAC.LOCAL:7878/#/networks/a";
    expect(scannable(["http://192.168.1.20/#/networks/a", link])).toBe(link);
  });

  it.each([
    "10.0.0.2",
    "172.16.0.2",
    "172.31.255.254",
    "192.168.1.2",
    "169.254.1.2",
    "[fe80::2]",
    "[febf::2]",
    "[fc00::2]",
    "[fdff::2]",
  ])("offers HTTP on private or link-local %s", (host) => {
    const link = `http://${host}:7878/#/networks/a`;
    expect(scannable(["http://127.0.0.1/#/networks/a", link, "http://10.0.0.3/#/networks/a"])).toBe(
      link,
    );
  });

  it.each([
    "127.0.0.1",
    "127.1.2.3",
    "localhost",
    "[::1]",
    "8.8.8.8",
    "node.example",
    "example-mac.local.example",
    "example-maclocal",
    "172.15.255.254",
    "172.32.0.2",
    "[2001:db8::2]",
    "[fe7f::2]",
    "[fec0::2]",
  ])("does not offer HTTP on %s", (host) => {
    expect(scannable([`http://${host}/#/networks/a`])).toBeUndefined();
  });

  it("ignores malformed links and other protocols", () => {
    expect(
      scannable([
        "not a link",
        "https://[invalid",
        "http://[invalid",
        "ftp://10.0.0.2",
        "ftp://example-mac.local",
      ]),
    ).toBeUndefined();
    expect(scannable(["https://[invalid", "http://10.0.0.2/#/networks/a"])).toBe(
      "http://10.0.0.2/#/networks/a",
    );
    expect(scannable([])).toBeUndefined();
  });
});

describe("lanUrls", () => {
  it("keeps .local names and the first private URL in original order", () => {
    const urls = [
      "http://node.local:7878/",
      "http://192.168.1.2:7878/",
      "http://172.17.0.1:7878/",
      "http://192.168.64.1:7878/",
      "http://OTHER.LOCAL:7878/",
      "http://10.211.55.2:7878/",
    ];
    expect(lanUrls(urls)).toEqual({ primary: [0, 1, 4], folded: [2, 3, 5] });
  });

  it.each(["10.0.0.2", "172.16.0.2", "192.168.1.2", "169.254.1.2", "[fe80::2]", "[fc00::2]"])(
    "keeps the first private or link-local URL %s without a .local name",
    (host) => {
      expect(lanUrls([`http://${host}:7878/`, "http://172.17.0.1:7878/"])).toEqual({
        primary: [0],
        folded: [1],
      });
    },
  );

  it("keeps the private URL's position when it precedes .local names", () => {
    expect(lanUrls(["http://10.0.0.2/", "http://node.local/", "http://172.17.0.1/"])).toEqual({
      primary: [0, 1],
      folded: [2],
    });
  });

  it("has nothing folded when all URLs are primary", () => {
    expect(lanUrls(["http://node.local/", "http://10.0.0.2/"])).toEqual({
      primary: [0, 1],
      folded: [],
    });
    expect(lanUrls(["http://node.local/"])).toEqual({ primary: [0], folded: [] });
  });

  it("handles empty input", () => {
    expect(lanUrls([])).toEqual({ primary: [], folded: [] });
  });
});

describe("phoneLinks", () => {
  it("excludes hosted invites that send the phone back to itself", () => {
    const bytes = (b: number, n = 32) => encode(new Uint8Array(n).fill(b));
    const invite = (at: string) =>
      formatInvite({
        network: bytes(1),
        id: bytes(3, 16),
        key: bytes(2),
        at,
      });
    const lan = twinLink("http://192.168.1.20:7878", invite("http://192.168.1.20:7878"));
    const web = (at: string) => twinLink("https://app.example", invite(at));
    expect(
      phoneLinks([
        web("http://127.0.1.2:7878"),
        web("https://[::ffff:127.0.0.1]"),
        "https://[::1]/#/networks/a",
        lan,
        web("https://node.example"),
      ]),
    ).toEqual([web("https://node.example"), lan]);
  });

  it("offers every link another device could open, the scannable one first", () => {
    const links = [
      "http://127.0.0.1:7878/#/networks/a",
      "http://box.example:8080/#/networks/a",
      "http://mac.local:7878/#/networks/a",
      "http://192.168.1.20:7878/#/networks/a",
      "http://localhost:7878/#/networks/a",
    ];
    expect(phoneLinks(links)).toEqual([
      "http://mac.local:7878/#/networks/a",
      "http://box.example:8080/#/networks/a",
      "http://192.168.1.20:7878/#/networks/a",
    ]);
    expect(phoneLinks(links).map(linkHost)).toEqual(["mac.local", "box.example", "192.168.1.20"]);
  });

  it("offers nothing when only this machine could open the invite", () => {
    expect(
      phoneLinks(["http://127.0.0.1:7878/#/networks/a", "http://[::1]:7878/#/networks/a"]),
    ).toEqual([]);
  });

  it("finds the link on this page's origin, as a relay's", () => {
    const links = [
      "http://mac.local:7878/#/networks/a",
      "https://relay.example/#/networks/a?via=b",
    ];
    expect(sameOrigin(links, "https://relay.example")).toBe(links[1]);
    expect(sameOrigin(links, "http://127.0.0.1:7878")).toBeUndefined();
  });
});

it("groups a Node's app, phones and other browsers apart", () => {
  expect(deviceKind({ app: true, os: "macos" })).toBe("node");
  expect(deviceKind({ app: true, os: "windows" })).toBe("node");
  expect(deviceKind({ app: false, os: "android" })).toBe("phone");
  expect(deviceKind({ app: false, os: "ios" })).toBe("phone");
  expect(deviceKind({ app: false, os: "macos" })).toBe("browser");
  expect(deviceKind({ app: false, os: "" })).toBe("browser");
});

it("takes a device name as the Node does", () => {
  expect(deviceName("  Kitchen tablet ")).toBe("Kitchen tablet");
  expect(deviceName("折".repeat(21))).toBe("折".repeat(21));
  for (const bad of ["", "   ", "折".repeat(22), "a\nb", "a\u0085b"])
    expect(deviceName(bad)).toBeUndefined();
});
