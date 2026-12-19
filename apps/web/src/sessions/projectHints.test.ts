import { expect, it } from "vitest";
import { machineHints } from "./projectHints.ts";

const mac = { key: "a", name: "studio" };
const laptop = { key: "b", name: "laptop" };

it("tells same-named projects on different machines apart by machine", () => {
  const hints = machineHints([
    { id: "1", path: "/Users/ada/src/svc", node: mac },
    { id: "2", path: "/home/lin/src/svc", node: laptop },
    { id: "3", path: "/Users/ada/src/web", node: mac },
  ]);
  expect(hints).toEqual(
    new Map([
      ["1", "studio"],
      ["2", "laptop"],
    ]),
  );
});

it("leaves same-named projects on one machine to their directories", () => {
  expect(
    machineHints([
      { id: "1", path: "/a/svc", node: mac },
      { id: "2", path: "/b/svc", node: mac },
      { id: "3", path: "/c/svc", node: laptop },
    ]).size,
  ).toBe(0);
});

it("always names the machine for remote projects, keeping directory hints when duplicated", () => {
  const hints = machineHints(
    [
      { id: "1", path: "/Users/ada/src/web", node: mac },
      { id: "2", path: "/home/lin/src/api", node: laptop },
      { id: "3", path: "/a/dup", node: laptop },
      { id: "4", path: "/b/dup", node: laptop },
      { id: "5", path: "/Users/ada/src/svc", node: mac },
      { id: "6", path: "/home/lin/src/svc", node: laptop },
    ],
    mac.key,
  );
  expect(hints).toEqual(
    new Map([
      ["2", "laptop"],
      ["3", "a · laptop"],
      ["4", "b · laptop"],
      ["5", "studio"],
      ["6", "laptop"],
    ]),
  );
});
