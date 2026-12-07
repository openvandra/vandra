"use client"

import * as React from "react"
import {
  closestCenter,
  DndContext,
  getClientRect,
  KeyboardSensor,
  MouseSensor,
  TouchSensor,
  useSensor,
  useSensors,
  type Announcements,
  type CollisionDetection,
  type DragEndEvent,
  type DragStartEvent,
  type KeyboardCoordinateGetter,
  type Modifier,
} from "@dnd-kit/core"
import {
  SortableContext,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable"
import { CSS } from "@dnd-kit/utilities"
import { centerReach, fits, nextCenter } from "./sortable-list"

/**
 * Where a row of the sidebar was dropped, for the app to keep: a project
 * among the projects, a conversation in its own list (the pinned, for one
 * pinned). Before or after a row of that list, by id.
 */
type AppSidebarMove =
  | { project: string; before?: string; after?: string }
  | { conversation: string; before?: string; after?: string }

/** The list a row is dragged in: "pinned", or the app's own name for it. */
type RowData = {
  kind: "project" | "conversation"
  list: string
  id: string
  title: string
  /**
   * Shown under a list cut short, as the one the reader is at, though its
   * place is among those hidden: it may move up among the rows shown, but
   * none is dropped by it, so none goes among the hidden.
   */
  beyond?: boolean
}

/** The words the sidebar says to a screen reader while a row is dragged. */
type SortLabels = {
  pickedUp: (title: string) => string
  over: (title: string, over: string) => string
  dropped: (title: string) => string
  cancelled: (title: string) => string
}

const defaultSortLabels: SortLabels = {
  pickedUp: (title) => `Picked up ${title}`,
  over: (title, over) => `${title} is over ${over}`,
  dropped: (title) => `Dropped ${title}`,
  cancelled: (title) => `${title} was put back`,
}

/** The pinned conversations' list. */
const PINNED = "pinned"

/** Whether rows can be dragged. */
const Sorting = React.createContext(false)

/** The attribute that marks the rows of a list, by `listKey`. */
const LIST = "data-sort-list"
/** The attribute that marks a row shown beyond them. */
const BEYOND = "data-sort-beyond"
const listKey = (data: RowData) => `${data.kind}:${data.list}`

/** How far what holds `node` is scrolled down, all told. */
function scrolled(node: Element | null) {
  let sum = 0
  for (let e = node?.parentElement; e; e = e.parentElement) sum += e.scrollTop
  return sum
}

type Reach = { row: Element | null; up: number; down: number; at: number }

function listRows(row: Element) {
  const key = row.getAttribute(LIST)
  return [...document.querySelectorAll(`[${LIST}]`)]
    .filter((node) => node.getAttribute(LIST) === key)
    .filter((node) => node === row || !node.hasAttribute(BEYOND))
}

function reach(row: Element): Reach {
  return {
    row,
    ...centerReach(
      getClientRect(row, { ignoreTransform: true }),
      listRows(row).map((node) => getClientRect(node, { ignoreTransform: true }))
    ),
    at: scrolled(row),
  }
}

const dataOf = (data: unknown) => data as RowData | undefined

const keyboardCoordinates: KeyboardCoordinateGetter = (
  event,
  { context, currentCoordinates }
) => {
  if (event.code !== "ArrowUp" && event.code !== "ArrowDown") return
  event.preventDefault()
  const active = dataOf(context.active?.data.current)
  if (!active || !context.collisionRect) return
  const center = context.collisionRect.top + context.collisionRect.height / 2
  const centers = context.droppableContainers.getEnabled().flatMap((entry) => {
    const rect = context.droppableRects.get(entry.id)
    return rect && fits(active, dataOf(entry.data.current))
      ? [rect.top + rect.height / 2]
      : []
  })
  const target = nextCenter(center, centers, event.code === "ArrowDown" ? 1 : -1)
  if (target === undefined) return
  return { x: currentCoordinates.x, y: currentCoordinates.y + target - center }
}

/**
 * Lets the sidebar's rows be dragged, with a pointer (once moved a few
 * pixels: a click still goes), a finger (held a moment) or the keys
 * (Space, then the arrows), as `onArrange` keeps them. Without it, none
 * is.
 */
function SidebarSort({
  onArrange,
  labels: labelsProp,
  children,
}: {
  onArrange: ((move: AppSidebarMove) => void) | undefined
  labels?: Partial<SortLabels>
  children: React.ReactNode
}) {
  const labels = { ...defaultSortLabels, ...labelsProp }
  const sensors = useSensors(
    // PointerSensor also takes touch pointers, bypassing the hold to scroll.
    // Rows move only up and down, so only moving down or up takes hold:
    // a click made while the cursor still drifts sideways stays a click.
    useSensor(MouseSensor, { activationConstraint: { distance: { y: 10 } } }),
    useSensor(TouchSensor, {
      activationConstraint: { delay: 450, tolerance: 5 },
    }),
    // Space takes hold of a row: Enter still opens its link.
    useSensor(KeyboardSensor, {
      coordinateGetter: keyboardCoordinates,
      keyboardCodes: {
        start: ["Space"],
        cancel: ["Escape"],
        end: ["Space", "Enter"],
      },
    })
  )
  // A row moves only up and down, within its own list: one carried
  // sideways would widen the sidebar past its edge, and the sidebar would
  // scroll sideways after it; one carried past its list could be dropped
  // by none. What the sidebar scrolls while it moves is added after this,
  // so it comes off the bounds.
  const [, refreshBounds] = React.useReducer((value) => value + 1, 0)
  const membership = React.useRef<MutationObserver | null>(null)
  const stop = () => {
    membership.current?.disconnect()
    membership.current = null
  }
  React.useEffect(() => () => membership.current?.disconnect(), [])
  const bounds = React.useRef<Reach>({ row: null, up: 0, down: 0, at: 0 })
  const withinList: Modifier = ({ transform }) => {
    const { row, up, down, at } = bounds.current
    const moved = scrolled(row) - at
    const y = Math.max(up - moved, Math.min(transform.y, down - moved))
    return { ...transform, x: 0, y }
  }
  const start = (event: DragStartEvent) => {
    const target = event.activatorEvent.target
    const row = target instanceof Element ? target.closest(`[${LIST}]`) : null
    if (!row) return
    bounds.current = reach(row)
    let members = listRows(row)
    // Ignore sortable translations when mirrored state changes the list.
    // Keep the original scroll baseline: dnd-kit still adds that delta.
    membership.current = new MutationObserver(() => {
      if (!row.isConnected) {
        document.dispatchEvent(new KeyboardEvent("keydown", { code: "Escape", bubbles: true }))
        return
      }
      const current = listRows(row)
      if (
        current.length === members.length &&
        current.every((node, i) => node === members[i])
      ) return
      members = current
      bounds.current = { ...reach(row), at: bounds.current.at }
      refreshBounds()
    })
    membership.current.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: [LIST, BEYOND],
    })
  }
  const collisions: CollisionDetection = (args) => {
    const active = dataOf(args.active.data.current)
    return closestCenter({
      ...args,
      droppableContainers: args.droppableContainers.filter(
        (c) => active !== undefined && fits(active, dataOf(c.data.current))
      ),
    })
  }
  if (!onArrange) return children

  const titleOf = (data: unknown) => dataOf(data)?.title ?? ""
  const announcements: Announcements = {
    onDragStart: ({ active }) => labels.pickedUp(titleOf(active.data.current)),
    onDragOver: ({ active, over }) =>
      over
        ? labels.over(titleOf(active.data.current), titleOf(over.data.current))
        : undefined,
    onDragEnd: ({ active }) => labels.dropped(titleOf(active.data.current)),
    onDragCancel: ({ active }) =>
      labels.cancelled(titleOf(active.data.current)),
  }
  const end = (event: DragEndEvent) => {
    stop()
    const active = dataOf(event.active.data.current)
    const over = dataOf(event.over?.data.current)
    const move =
      active && over && fits(active, over)
        ? placed(event, active, over)
        : undefined
    // A row put back where it was took a click that wobbled: it goes on
    // as one. The click a drag that moved a row ends with is not one.
    if (!move || !active) return
    const swallow = (click: Event) => {
      click.preventDefault()
      click.stopPropagation()
    }
    window.addEventListener("click", swallow, { capture: true, once: true })
    setTimeout(() => window.removeEventListener("click", swallow, true))
    onArrange(
      active.kind === "project"
        ? { project: active.id, ...move }
        : { conversation: active.id, ...move }
    )
  }
  return (
    <DndContext
      sensors={sensors}
      collisionDetection={collisions}
      cancelDrop={() => !bounds.current.row?.isConnected}
      modifiers={[withinList]}
      autoScroll={{ threshold: { x: 0, y: 0.2 } }}
      accessibility={{ announcements }}
      onDragStart={start}
      onDragEnd={end}
      onDragCancel={stop}
    >
      <Sorting.Provider value>{children}</Sorting.Provider>
    </DndContext>
  )
}

/**
 * Where active goes by over: after it, dragged down; before it, dragged
 * up. None where it is dropped on itself.
 */
function placed(
  event: DragEndEvent,
  active: RowData,
  over: RowData
): { before?: string; after?: string } | undefined {
  if (over.id === active.id) return undefined
  const from = event.active.data.current?.sortable?.index as number | undefined
  const to = event.over?.data.current?.sortable?.index as number | undefined
  const down = from !== undefined && to !== undefined && from < to
  return down ? { after: over.id } : { before: over.id }
}

/** A list whose rows can be dragged, by their ids. */
function SortableList({
  ids,
  children,
}: {
  ids: string[]
  children: React.ReactNode
}) {
  return (
    <SortableContext items={ids} strategy={verticalListSortingStrategy}>
      {children}
    </SortableContext>
  )
}

/**
 * A row's part in a drag: the element it moves, the element that takes
 * hold of it (the pointer's and the keys'), and how it shows. Rows are
 * told apart by kind, a project's id and a conversation's never one.
 */
function useSortableRow(data: RowData, fixed = false) {
  const sorting = React.useContext(Sorting)
  const enabled = sorting && !fixed
  const sortable = useSortable({
    id: `${data.kind}:${data.id}`,
    data,
    disabled: !enabled,
  })
  const moving = sortable.transform !== null
  return {
    ref: sortable.setNodeRef,
    // On the element it moves, the rows of its list told by it.
    list: enabled
      ? { [LIST]: listKey(data), ...(data.beyond ? { [BEYOND]: "" } : {}) }
      : {},
    style: {
      transform: CSS.Translate.toString(sortable.transform),
      // The theme's motion, none where the reader asks for less.
      transition: moving
        ? "transform var(--motion-size) var(--ease-ui)"
        : undefined,
    } satisfies React.CSSProperties,
    // Its listeners on the row; its description on what has the keys.
    hold: enabled
      ? {
          ...sortable.listeners,
          // A link's own drag is not this one.
          onDragStart: (event: React.DragEvent) => event.preventDefault(),
        }
      : {},
    described: enabled
      ? {
          "aria-roledescription": sortable.attributes["aria-roledescription"],
          "aria-describedby": sortable.attributes["aria-describedby"],
        }
      : {},
    dragging: sortable.isDragging,
    // Over itself, as one is as it is taken hold of, it is over none.
    over: sortable.isOver && !sortable.isDragging,
  }
}

export {
  PINNED,
  SidebarSort,
  SortableList,
  useSortableRow,
  type AppSidebarMove,
  type SortLabels,
}
