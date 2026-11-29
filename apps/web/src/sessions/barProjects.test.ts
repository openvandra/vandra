import { expect, test } from "vitest";
import { projectPage, projectsTap } from "./barProjects.ts";

test("the projects button opens the list over a conversation, and elsewhere goes to the machine's page", () => {
  const there = { node: "n2" };
  expect(projectPage({ kind: "conversation", id: "c" }, there)).toBeNull();
  expect(projectPage({ kind: "project", path: "/src/app" }, there)).toBeNull();
  expect(projectPage({ kind: "new" }, {})).toBeNull();
  expect(projectPage({ kind: "new", project: "/src/app" }, there)).toEqual({
    kind: "project",
    path: "/src/app",
    node: "n2",
  });
  expect(projectPage({ kind: "settings" }, {})).toEqual({ kind: "new" });
  expect(projectPage({ kind: "usage" }, there)).toEqual({ kind: "new", node: "n2" });
});

test("on its page it shows and hides the list; elsewhere it goes there, the list closed", () => {
  const phone = { phone: true, here: true, sheet: false, docked: false };
  expect(projectsTap(phone)).toBe("show");
  expect(projectsTap({ ...phone, sheet: true })).toBe("hide");
  expect(projectsTap({ ...phone, here: false })).toBe("go");

  const wide = { phone: false, here: true, sheet: false, docked: true };
  expect(projectsTap(wide)).toBe("hide");
  expect(projectsTap({ ...wide, docked: false })).toBe("show");
  // Docked beside another page, it is not the button's list: it goes.
  expect(projectsTap({ ...wide, here: false })).toBe("go");
});
