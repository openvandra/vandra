import { describe, expect, it } from "vitest"

import { childFold } from "./child-fold.ts"

type Row = { id: string; status?: string; children?: Row[] }

const children: Row[] = [
  { id: "done1" },
  { id: "busy", status: "running" },
  { id: "done2", children: [{ id: "asks", status: "waiting" }] },
  { id: "done3", children: [{ id: "open" }] },
  { id: "done4" },
  { id: "done5" },
]

describe("childFold", () => {
  it("folds all but those that want the reader or hold the current one", () => {
    const fold = childFold(children, false, "open")
    expect(fold.shown.map((row) => row.child.id)).toEqual([
      "busy",
      "done2",
      "done3",
    ])
    expect(fold.folded).toBe(3)
  })

  it("opened, lists them all in their order, the folded ones marked", () => {
    const fold = childFold(children, true, undefined)
    expect(
      fold.shown.map((row) => `${row.child.id}${row.folded ? "*" : ""}`)
    ).toEqual(["done1*", "busy", "done2", "done3*", "done4*", "done5*"])
    expect(fold.folded).toBe(4)
  })

  it("keeps a child while one under it waits, and folds it once that is done", () => {
    const tree = (status?: string): Row[] => [
      { id: "a", children: [{ id: "b", children: [{ id: "c", ...(status ? { status } : {}) }] }] },
      { id: "d" },
    ]
    const shown = (rows: Row[]) =>
      childFold(rows, false, undefined).shown.map((row) => row.child.id)
    expect(shown(tree())).toEqual([])
    expect(shown(tree("waiting"))).toEqual(["a"])
    expect(shown(tree())).toEqual([])
  })

  it("follows the open conversation while the parent is folded", () => {
    const shown = (current: string) =>
      childFold(children, false, current).shown.map((row) => row.child.id)
    expect(shown("done1")).toEqual(["done1", "busy", "done2"])
    expect(shown("done5")).toEqual(["busy", "done2", "done5"])
    expect(childFold(children, false, "done5").folded).toBe(3)
  })
})
