import { expect, it } from "vitest";
import { networksOf } from "./foundNetworks.ts";

const found = (name: string, network: string, networkName?: string) => ({
  name,
  key: `${name}-key`,
  link: `vandra://networks/${network}/invites/${name}`,
  network,
  ...(networkName && { networkName }),
});

it("shows one Network for its Nodes, knocking on the first by name", () => {
  const [other, home] = networksOf([
    found("laptop", "aa", "Home"),
    found("studio", "aa", "Home"),
    found("desk", "bb"),
    found("box", "aa", "Home"),
  ]);
  expect(home).toMatchObject({ network: "aa", name: "Home", node: { name: "box" } });
  expect(home!.nodes.map((n) => n.name)).toEqual(["box", "laptop", "studio"]);
  // A Node of an older version says no Network name: its own stands in,
  // and orders it.
  expect(other).toMatchObject({ network: "bb", name: "desk" });
});
