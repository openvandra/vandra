import { encodeShareLink } from "@vandra/app";
import { expect, test } from "vitest";
import { inviteFixture } from "./guestTestFixture.ts";
import { ownShareUrl, sharePage, shareValue } from "./shareAddress.ts";

const value = encodeShareLink(inviteFixture());

test("reads a pasted share link whole, as a fragment or bare, and refuses others", () => {
  expect(shareValue(` https://sharer.example:7985/#/share/${value} `)).toBe(value);
  expect(shareValue(`#/share/${value}`)).toBe(value);
  expect(shareValue(value)).toBe(value);
  expect(shareValue(`https://sharer.example/#/networks/abc`)).toBeUndefined();
  expect(shareValue(value.slice(0, 40))).toBeUndefined();
});

test("opens the link on the guest's own Vandra and refuses other schemes", () => {
  expect(ownShareUrl("mine.example:7985", value)).toBe(
    `https://mine.example:7985/#/share/${value}`,
  );
  expect(ownShareUrl("http://192.168.1.4:7985/x?y#z", value)).toBe(
    `http://192.168.1.4:7985/x/#/share/${value}`,
  );
  expect(ownShareUrl("javascript://%0aalert(1)", value)).toBeUndefined();
  expect(ownShareUrl("https://user:pw@mine.example", value)).toBeUndefined();
  expect(ownShareUrl("", value)).toBeUndefined();
});

test("opens a share link on a relay's page unless this page is HTTPS", () => {
  const relays = [
    { url: "wss://plain.example/", connected: true, page: "" },
    { url: "wss://down.example/", connected: false, page: "https://down.example/" },
    { url: "ws://insecure.example/", connected: true, page: "http://insecure.example/" },
    { url: "wss://relay.example/", connected: true, page: "https://page.example/app" },
  ];
  expect(sharePage("http://127.0.0.1:7878", relays)).toBe("https://page.example/app/");
  expect(sharePage("https://node.example", relays)).toBe("https://node.example/");
  expect(sharePage("http://127.0.0.1:7878", relays.slice(0, 3))).toBe("http://127.0.0.1:7878/");
});
