import { expect, it } from "vitest"
import { centerReach, fits, nextCenter } from "./sortable-list"

it("lets both tall and short row centres reach the other row with pointer or keys", () => {
  const tall = { top: 0, bottom: 300 }
  const short = { top: 316, bottom: 346 }
  const rows = [tall, short]
  const down = nextCenter(150, [150, 331], 1)!
  const up = nextCenter(331, [150, 331], -1)!
  expect(down).toBe(331)
  expect(up).toBe(150)
  expect(centerReach(tall, rows).down).toBeGreaterThanOrEqual(down - 150)
  expect(centerReach(short, rows).up).toBeLessThanOrEqual(up - 331)
  expect(nextCenter(331, [150, 331], 1)).toBeUndefined()
})

it("keeps a beyond-cut row over itself without making it another row's drop target", () => {
  const active = { kind: "conversation" as const, list: "orchard", id: "open", beyond: true }
  expect(fits(active, active)).toBe(true)
  expect(fits({ ...active, id: "first", beyond: false }, active)).toBe(false)
  expect(fits(active, { ...active, id: "first", beyond: false })).toBe(true)
  expect(fits(active, { ...active, list: "harbor" })).toBe(false)
})
