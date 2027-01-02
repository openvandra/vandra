import { expect, test } from "nsh/test";
import { areaNavigation } from "./area-navigation.ts";

test("network sidebar lists all machines, highlights only the active machine, and routes selection by id", () => {
  const selected: string[] = [];
  const machines = [
    { id: "node-a", name: "Mac mini", os: "macos" },
    { id: "node-b", name: "Linux box", os: "linux" },
    { id: "node-c", name: "Mac mini", os: "macos" },
  ];

  const onMachine = areaNavigation({
    page: "machine",
    networkPage: "name",
    nodeId: "node-b",
    nodeName: "Linux box",
    nodeOS: "linux",
    machines,
    onPage: () => {},
    onMachine: (id) => selected.push(id),
    onNetwork: () => {},
  });

  expect(onMachine?.title).toBe("Network");
  const machineItems = onMachine?.sections[1]?.items ?? [];
  expect(machineItems.map((item) => [item.id, item.label, item.icon, item.current])).toEqual([
    ["machine:node-a", "Mac mini", "Apple", false],
    ["machine:node-b", "Linux box", "Computer", true],
    ["machine:node-c", "Mac mini", "Apple", false],
    ["add", "Add a machine", "PlusSign", false],
  ]);

  machineItems[0]?.onSelect();
  machineItems[2]?.onSelect();
  expect(selected).toEqual(["node-a", "node-c"]);

  const onLan = areaNavigation({
    page: "network-settings",
    networkPage: "lan",
    nodeId: "node-c",
    nodeName: "Mac mini",
    nodeOS: "macos",
    machines,
    onPage: () => {},
    onMachine: () => {},
    onNetwork: () => {},
  });
  expect(onLan?.sections[1]?.items.map((item) => [item.id, item.current])).toEqual([
    ["machine:node-a", false],
    ["machine:node-b", false],
    ["machine:node-c", true],
    ["add", false],
  ]);

  const onAll = areaNavigation({
    page: "machines",
    networkPage: "name",
    nodeId: "node-b",
    nodeName: "Linux box",
    nodeOS: "linux",
    machines,
    onPage: () => {},
    onMachine: () => {},
    onNetwork: () => {},
  });
  expect(onAll?.sections[0]?.items[0]?.current).toBe(true);
  expect(onAll?.sections[1]?.items.every((item) => !item.current)).toBe(true);
});

test("network sidebar falls back to the active node when topology machines are empty", () => {
  const selected: string[] = [];
  const nav = areaNavigation({
    page: "machine",
    networkPage: "name",
    nodeId: "node-a",
    nodeName: "Local",
    nodeOS: "macos",
    machines: [],
    onPage: () => {},
    onMachine: (id) => selected.push(id),
    onNetwork: () => {},
  });

  const machineItems = nav?.sections[1]?.items ?? [];
  expect(machineItems.map((item) => [item.id, item.label, item.current])).toEqual([
    ["machine:node-a", "Local", true],
    ["add", "Add a machine", false],
  ]);
  machineItems[0]?.onSelect();
  expect(selected).toEqual(["node-a"]);
});
