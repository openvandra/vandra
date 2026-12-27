import { expect, open, test } from "nsh/test";

test("returning from background resumes once; temporary inactivity does not", async () => {
  const app = await open("../../LifecycleProbe.tsx");
  await app.setLifecycle("inactive");
  await app.setLifecycle("active");
  expect(app.storage().resumed).toBe("0");
  await app.setLifecycle("background");
  await app.setLifecycle("inactive");
  await app.setLifecycle("active");
  await app.waitUntil(() => app.storage().resumed === "1");
  await app.setLifecycle("active");
  expect(app.storage().resumed).toBe("1");
});
