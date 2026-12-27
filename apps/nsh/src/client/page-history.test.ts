import { expect, test } from "nsh/test";
import { PageHistory } from "./page-history.ts";

test("new navigation after back discards the forward branch", () => {
  const history = new PageHistory();
  history.push({ page: "conversations", session: "first" });
  history.push({ page: "machine" });
  expect(history.move(-1)?.session).toBe("first");
  history.push({ page: "network" });
  expect(history.forward).toBe(false);
  expect(history.move(-1)?.session).toBe("first");
});

test("navigation retains a bounded history and ignores duplicate destinations", () => {
  const history = new PageHistory();
  for (let i = 0; i < 100; i++) history.push({ page: "conversations", session: String(i) });
  history.push({ page: "conversations", session: "99" });
  let steps = 0;
  while (history.move(-1)) steps++;
  expect(steps).toBe(63);
  expect(history.back).toBe(false);
});

test("a search typed in place returns with its last text, not a step per key", () => {
  const history = new PageHistory();
  history.push({ page: "search", search: "b" });
  history.replace({ page: "search", search: "build" });
  history.push({ page: "conversations", session: "found" });
  expect(history.move(-1)?.search).toBe("build");
  expect(history.move(-1)?.page).toBe("conversations");
});

test("a cleared history leads nowhere but home", () => {
  const history = new PageHistory();
  history.push({ page: "machine" });
  history.push({ page: "settings" });
  history.move(-1);
  history.clear();
  expect([history.back, history.forward]).toEqual([false, false]);
  history.push({ page: "usage" });
  expect(history.move(-1)?.page).toBe("conversations");
});
