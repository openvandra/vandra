"use client"

import * as React from "react"
import {
  closestCenter,
  DndContext,
  KeyboardSensor,
  PointerSensor,
  TouchSensor,
  useDroppable,
  useSensor,
  useSensors,
  type Announcements,
  type CollisionDetection,
  type DragEndEvent,
  type DragStartEvent,
} from "@dnd-kit/core"
import {
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable"
import { CSS } from "@dnd-kit/utilities"

/**
 * Where a row of the sidebar was dropped, for the app to keep: a project
 * among the projects; a conversation in the pinned or in its own list.
 * Before or after a row of the list it was dropped in (by id), or at its
 * end with neither.
 */
type AppSidebarMove =
  | { project: string; before?: string; after?: string }
  | {
      conversation: string
      /** Dropped among the pinned, or out of them. */
      pinned: boolean
      before?: string
      after?: string
    }

/** The list a row is dragged in: "pinned", or the app's own name for it. */
type RowData = {
  kind: "project" | "conversation" | "list"
  list: string
  id: string
  title: string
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

const Sorting = React.createContext<{
  enabled: boolean
  dragging: RowData | null
}>({ enabled: false, dragging: null })

/** Whether rows can be dragged, and which one is. */
const useSorting = () => React.useContext(Sorting)

const dataOf = (data: unknown) => data as RowData | undefined

/**
 * What a row may be dropped by: a project by the projects of its list; a
 * conversation by those of its own list or the pinned, or, one pinned, of
 * any list.
 */
function fits(active: RowData, target: RowData | undefined) {
  if (!target) return false
  if (active.kind === "project")
    return target.kind === "project" && target.list === active.list
  if (target.kind === "project") return false
  return (
    target.list === active.list ||
    target.list === PINNED ||
    active.list === PINNED
  )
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
  const [dragging, setDragging] = React.useState<RowData | null>(null)
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
    useSensor(TouchSensor, {
      activationConstraint: { delay: 250, tolerance: 8 },
    }),
    // Space takes hold of a row: Enter still opens its link.
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
      keyboardCodes: {
        start: ["Space"],
        cancel: ["Escape"],
        end: ["Space", "Enter"],
      },
    })
  )
  const collisions: CollisionDetection = (args) => {
    const active = dataOf(args.active.data.current)
    return closestCenter({
      ...args,
      droppableContainers: args.droppableContainers.filter(
        (c) => active !== undefined && fits(active, dataOf(c.data.current))
      ),
    })
  }
  const value = React.useMemo(() => ({ enabled: true, dragging }), [dragging])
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
  const start = (event: DragStartEvent) =>
    setDragging(dataOf(event.active.data.current) ?? null)
  const end = (event: DragEndEvent) => {
    setDragging(null)
    // The click a drag ends with is not one.
    const swallow = (click: Event) => {
      click.preventDefault()
      click.stopPropagation()
    }
    window.addEventListener("click", swallow, { capture: true, once: true })
    setTimeout(() => window.removeEventListener("click", swallow, true))
    const active = dataOf(event.active.data.current)
    const over = dataOf(event.over?.data.current)
    if (!active || !over || !fits(active, over)) return
    const move = placed(event, active, over)
    if (!move) return
    onArrange(
      active.kind === "project"
        ? { project: active.id, ...move }
        : { conversation: active.id, pinned: over.list === PINNED, ...move }
    )
  }
  return (
    <DndContext
      sensors={sensors}
      collisionDetection={collisions}
      accessibility={{ announcements }}
      onDragStart={start}
      onDragEnd={end}
      onDragCancel={() => setDragging(null)}
    >
      <Sorting.Provider value={value}>{children}</Sorting.Provider>
    </DndContext>
  )
}

/**
 * Where active goes by over: after it, dragged down its own list; before
 * it otherwise; at the end of a list dropped on as a whole. None where it
 * is dropped on itself.
 */
function placed(
  event: DragEndEvent,
  active: RowData,
  over: RowData
): { before?: string; after?: string } | undefined {
  if (over.kind === "list") return {}
  if (over.id === active.id) return undefined
  const from = event.active.data.current?.sortable?.index as number | undefined
  const to = event.over?.data.current?.sortable?.index as number | undefined
  const down =
    over.list === active.list &&
    from !== undefined &&
    to !== undefined &&
    from < to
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
  const { enabled: sorting } = useSorting()
  const enabled = sorting && !fixed
  const sortable = useSortable({
    id: `${data.kind}:${data.id}`,
    data,
    disabled: !enabled,
  })
  const moving = sortable.transform !== null
  return {
    ref: sortable.setNodeRef,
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

/** A list dropped on as a whole: e.g. the pinned, while it has none. */
function useDropList(list: string, title: string) {
  const { enabled } = useSorting()
  return useDroppable({
    id: `list:${list}`,
    data: { kind: "list", list, id: list, title } satisfies RowData,
    disabled: !enabled,
  })
}

export {
  PINNED,
  SidebarSort,
  SortableList,
  useDropList,
  useSortableRow,
  useSorting,
  type AppSidebarMove,
  type SortLabels,
}
