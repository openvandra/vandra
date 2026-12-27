import { expect, open, test } from "nsh/test";

test("NativeApp mounts cleanly on a paired Node without TDZ crash and switches Nodes", async () => {
  const app = await open("./PairedMountProbe.tsx", { width: 1000, height: 760 });
  await app.waitUntil(() => app.storage()["paired-mounted"] === "yes", { timeout: 3000 });
  await app.waitUntil(() => app.texts().includes("Node A"), { timeout: 3000 });
  await app.press("id:switch-b");
  await app.waitUntil(() => app.storage()["paired-node"] === "node-b", { timeout: 3000 });
  expect(app.texts().includes("Node B")).toBe(true);
});
