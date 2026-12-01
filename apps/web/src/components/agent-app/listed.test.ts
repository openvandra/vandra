import { expect, test } from "vitest"
import { listed, listExpansion } from "./listed.ts"

const rows = Array.from({ length: 8 }, (_, i) => ({
  id: `c${i}`,
  ...(i === 6 ? { children: [{ id: "c6.sub" }] } : {}),
}))
const ids = (list: { id: string }[]) => list.map((r) => r.id)

test("a list shows its first rows, and the current one where it is further down", () => {
  expect(ids(listed(rows, 3, undefined))).toEqual(["c0", "c1", "c2"])
  expect(ids(listed(rows, 3, "c1"))).toEqual(["c0", "c1", "c2"])
  expect(ids(listed(rows, 3, "c7"))).toEqual(["c0", "c1", "c2", "c7"])
  expect(ids(listed(rows, 3, "c6.sub"))).toEqual(["c0", "c1", "c2", "c6"])
  expect(ids(listed(rows, 3, "gone"))).toEqual(["c0", "c1", "c2"])
})


test("only complete lists expand in place, including after their count changes", () => {
  expect(listExpansion(8, 8, 3)).toBe("toggle")
  expect(listExpansion(8, 12, 3)).toBe("page")
  expect(listExpansion(2, 12, 3)).toBe("page")
  expect(listExpansion(0, 12, 3)).toBe("page")
  expect(listExpansion(3, 3, 3)).toBeUndefined()
  expect(listExpansion(0, 0, 3)).toBeUndefined()
})
