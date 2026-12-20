import { expect, test } from "vitest"
import { childFold, childSummary } from "./child-fold.ts"

test("a running child stays collapsed and expansion restores sibling order", () => {
  const children = [
    { id: "done" },
    { id: "busy", status: "running" as const },
    { id: "native", inline: true },
  ]
  expect(childFold(children, false).map((row) => row.id)).toEqual(["native"])
  expect(childFold(children, true).map((row) => row.id)).toEqual(["done", "busy", "native"])
})

test("the selected path and attention survive folding, inline tasks do not inflate counts", () => {
  const summary = childSummary([
    { id: "busy", status: "running" },
    { id: "selected", status: "waiting" },
  ], "selected")
  expect(childSummary([
    { id: "parent", summary, status: "error" },
    { id: "native", inline: true, status: "running" },
  ], "selected")).toEqual({ total: 3, running: 1, current: true, attention: "waiting" })
})

test("a saved close keeps only the selected path and releases it after navigation", () => {
  const leaves = [{ id: "selected" }, { id: "other" }]
  const branch = { id: "branch", summary: childSummary(leaves, "selected") }
  const siblings = [branch, { id: "sibling" }]
  expect(childFold(siblings, false, "selected")).toEqual([branch])
  expect(childFold(leaves, false, "selected")).toEqual([leaves[0]])
  expect(childFold(leaves, false, "elsewhere")).toEqual([])
})
