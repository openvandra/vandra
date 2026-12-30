import { type MediaItem, MessageScrollerNear } from "agentui/native";
import { computed, context, effect, type JSX, signal, View, type ViewRef } from "nsh";
import type { ImageErrorCode } from "../client/media.ts";
import { imageErrorText } from "./transcriptMedia.ts";

export type NearHandler = (
  blobs: readonly string[],
  watcher: object,
  visible: boolean,
  recover?: boolean,
) => undefined | (() => void);
export const NearImages = context<{
  near?: NearHandler;
  connected?: () => boolean;
  mediaRevision?: () => unknown;
  viewportLayout?: () => number;
  scroller?: number;
  viewport?: () => ViewRef | undefined;
}>({});

export type MeasuredBox = {
  bounds: { size: { width: number; height: number } };
  pagePosition: { x: number; y: number };
};

export type LayoutSize = { width: number; height: number };

// Track positive layout dimensions and reset when either dimension collapses to
// 0 so returning to the previous non-zero size still triggers a layout event.
export function nextLayoutSize(
  previous: LayoutSize | undefined,
  size: LayoutSize,
): { next: LayoutSize | undefined; changed: boolean } {
  if (size.width <= 0 || size.height <= 0) {
    return { next: undefined, changed: false };
  }
  if (
    !previous ||
    Math.abs(previous.width - size.width) > 0.5 ||
    Math.abs(previous.height - size.height) > 0.5
  ) {
    return { next: { width: size.width, height: size.height }, changed: true };
  }
  return { next: previous, changed: false };
}

export function isMeasuredVisible(at?: MeasuredBox, box?: MeasuredBox): boolean {
  if (!at || !box) return false;
  if (at.bounds.size.height <= 0 || at.bounds.size.width <= 0) return false;
  if (box.bounds.size.height <= 0 || box.bounds.size.width <= 0) return false;
  return (
    at.pagePosition.y + at.bounds.size.height > box.pagePosition.y &&
    at.pagePosition.y < box.pagePosition.y + box.bounds.size.height &&
    at.pagePosition.x + at.bounds.size.width > box.pagePosition.x &&
    at.pagePosition.x < box.pagePosition.x + box.bounds.size.width
  );
}

// The row may outlive its slot in the transcript. Keep the retry affordance
// local even in that gap, without making the row a source of blob authority.
type PreviewItem = MediaItem & { managed: boolean; error?: ImageErrorCode };

function unclaimed(item: PreviewItem) {
  return item.status === "pending" && item.hasLoadRequest && !item.managed;
}

export function previewGuard(source: () => PreviewItem[]) {
  const { connected, mediaRevision } = NearImages();
  const expired = signal<readonly string[]>([]);
  const original = computed(source);
  let lastRevision = mediaRevision?.();
  effect(() => {
    const rev = mediaRevision?.();
    const replaced = rev !== lastRevision;
    lastRevision = rev;
    const failed = expired();
    if (!failed.length) return;
    const still =
      connected?.() === false || replaced
        ? []
        : failed.filter((blob) => original().some((item) => item.id === blob && unclaimed(item)));
    if (still.length !== failed.length) expired.set(still);
  });
  const items = computed(() =>
    original().map((item) =>
      unclaimed(item) && item.id && expired().includes(item.id)
        ? {
            ...item,
            status: "error" as const,
            error: "timeout" as const,
            description: imageErrorText("timeout"),
          }
        : item,
    ),
  );
  return {
    items,
    // Ownership can change without changing the card's pending status.
    needsRecovery: computed(() => items().some(unclaimed)),
    fail: () => {
      const missed = original()
        .filter(unclaimed)
        .map((item) => item.id!);
      const previous = expired();
      if (previous.length !== missed.length || missed.some((id, i) => id !== previous[i]))
        expired.set(missed);
    },
    // A rejected press may never produce a state change. Keep Retry until
    // the scheduler actually accepts this particular image.
    retry: (blob: string, load?: (blob: string) => void) => load?.(blob),
  };
}

let nextRow = 0;

export function NearTranscriptImages(props: {
  blobs: readonly string[];
  guard?: ReturnType<typeof previewGuard>;
  children: JSX.Element;
}) {
  const { near, connected, mediaRevision, viewportLayout, scroller, viewport } = NearImages();
  const watcher = {};

  let frame: ViewRef | undefined;
  let lastFrameSize: LayoutSize | undefined;
  const frameLayout = signal(0);
  const key = computed(() => JSON.stringify(props.blobs));
  // Keep the native event id distinct across remounts, even if a live row
  // and its durable replacement display the very same pair of pictures.
  let previous: string | undefined;
  let token = "";
  const id = computed(() => {
    const value = key();
    if (value !== previous) {
      previous = value;
      token = String(++nextRow);
    }
    return token;
  });
  const margin = signal<{ id: string; inside: boolean } | undefined>(undefined);
  const nearby = computed(() => {
    const edge = margin();
    return edge?.id === id() ? edge.inside : undefined;
  });
  const visible = signal<string | undefined>(undefined);
  // A measured entry owns the same viewport lifetime as a native entry.
  // Completing a read must not unpin it under cache pressure. An attempt
  // counter guarantees subsequent recoveries (e.g. after reconnect or Duo
  // layout) always trigger the registration effect instead of no-oping.
  const recovery = signal<{ id: string; attempt: number } | undefined>(undefined);
  const pinned = computed(() => visible() === id());
  effect(() => {
    const blobs = key();
    // Re-register mounted watchers whenever TranscriptMedia is replaced
    // (reconnect, session switch, guest attach) or connection resumes.
    mediaRevision?.();
    if (connected?.() === false) return;
    const rec = recovery();
    const recover = rec?.id === id();
    const seen = pinned() || recover;
    if (seen || nearby()) return near?.(JSON.parse(blobs), watcher, seen, recover);
  });

  // Re-evaluate on layout/viewport changes (0-height startup, fold expand,
  // Duo fold/unfold) without polling.
  effect(() => {
    const guard = props.guard;
    if (!near || connected?.() === false || !guard?.needsRecovery()) return;
    mediaRevision?.();
    const layoutChange = frameLayout() + (viewportLayout?.() ?? 0);
    const ticket = id();
    const seen = pinned();
    // Measure on an unknown margin or entry, never on a confirmed exit unless
    // a viewport/frame layout change could have brought it back into view.
    if (!seen && nearby() === false && layoutChange === 0) return;
    let stopped = false;
    const expiry = setTimeout(() => {
      if (!stopped && id() === ticket && guard.needsRecovery()) guard.fail();
    }, 8500);
    const delay = seen || layoutChange > 0 ? 500 : 5000;
    const renew = setTimeout(async () => {
      if (stopped || !guard.needsRecovery()) return;
      const [at, box] = await Promise.all([frame?.measure(), viewport?.()?.measure()]).catch(
        () => [],
      );
      if (stopped || id() !== ticket || !guard.needsRecovery()) return;
      if ((at || box) && !isMeasuredVisible(at ?? undefined, box ?? undefined)) {
        clearTimeout(expiry);
        recovery.set(undefined);
        return;
      }
      if (seen || (at && box)) {
        const current = recovery();
        recovery.set({
          id: ticket,
          attempt: current?.id === ticket ? current.attempt + 1 : 1,
        });
      }
    }, delay);
    return () => {
      stopped = true;
      clearTimeout(renew);
      clearTimeout(expiry);
    };
  });
  return (
    <MessageScrollerNear
      scroller={scroller}
      id={id()}
      margin={400}
      onNearChange={({ near: seen, id: target }) => {
        if (target !== id()) return;
        margin.set({ id: target, inside: seen });
        if (!seen) {
          visible.set(undefined);
          recovery.set(undefined);
        }
      }}
    >
      <MessageScrollerNear
        scroller={scroller}
        id={id()}
        margin={0}
        onNearChange={({ near: seen, id: target }) => {
          if (target !== id()) return;
          visible.set(seen ? target : undefined);
          if (!seen) recovery.set(undefined);
        }}
      >
        <View
          ref={(ref) => {
            frame = ref;
          }}
          onLayout={({ bounds: { size } }) => {
            const update = nextLayoutSize(lastFrameSize, size);
            lastFrameSize = update.next;
            if (update.changed) frameLayout.set(frameLayout() + 1);
          }}
        >
          {props.children}
        </View>
      </MessageScrollerNear>
    </MessageScrollerNear>
  );
}
