import { expect, open, test } from "nsh/test";

test("runtime boundaries", async () => {
  const app = await open("../Probe.tsx");
  await app.waitUntil(() => app.storage().done === "true");
  const results = Object.fromEntries(
    Object.entries(app.storage()).filter(([key]) => !key.startsWith("state:")),
  );
  console.log(JSON.stringify(results));
  for (const [name, result] of Object.entries(results)) {
    if (name !== "done") expect({ name, result }).toEqual({ name, result: "pass" });
  }
});
