import { type MediaItem, MessageScrollerNear } from "agentui/native";
import { computed, context, effect, type JSX, signal, View, type ViewRef } from "nsh";

export type NearHandler = (
  blobs: readonly string[],
  watcher: object,
  visible: boolean,
  recover?: boolean,
) => undefined | (() => void);
export const NearImages = context<{
  near?: NearHandler;
  connected?: () => boolean;
  scroller?: number;
  viewport?: () => ViewRef | undefined;
}>({});

// The row may outlive its slot in the transcript. Keep the retry affordance
// local even in that gap, without making the row a source of blob authority.
type PreviewItem = MediaItem & { managed: boolean };

function unclaimed(item: PreviewItem) {
  return item.status === "pending" && item.hasLoadRequest && !item.managed;
}

export function previewGuard(source: () => PreviewItem[]) {
  const { connected } = NearImages();
  const expired = signal<readonly string[]>([]);
  const original = computed(source);
  effect(() => {
    const failed = expired();
    if (!failed.length) return;
    const still =
      connected?.() === false
        ? []
        : failed.filter((blob) => original().some((item) => item.id === blob && unclaimed(item)));
    if (still.length !== failed.length) expired.set(still);
  });
  const items = computed(() =>
    original().map((item) =>
      unclaimed(item) && item.id && expired().includes(item.id)
        ? { ...item, status: "error" as const }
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
  const { near, connected, scroller, viewport } = NearImages();
  const watcher = {};

  let frame: ViewRef | undefined;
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
  // Completing a read must not unpin it under cache pressure.
  const recovery = signal<string | undefined>(undefined);
  const pinned = computed(() => visible() === id());
  effect(() => {
    const blobs = key();
    const recover = recovery() === id();
    const seen = pinned() || recover;
    if (seen || nearby()) return near?.(JSON.parse(blobs), watcher, seen, recover);
  });

  // A one-shot check is enough: losing a queued or active read makes
  // needsRecovery true again, even when the card still shows pending.
  effect(() => {
    const guard = props.guard;
    if (!near || connected?.() === false || !guard?.needsRecovery()) return;
    const ticket = id();
    const seen = pinned();
    // Measure on an unknown margin or entry, never on a confirmed exit.
    if (!seen && nearby() === false) return;
    let stopped = false;
    const expiry = setTimeout(() => {
      if (!stopped && id() === ticket && guard.needsRecovery()) guard.fail();
    }, 8500);
    const renew = setTimeout(async () => {
      if (stopped || !guard.needsRecovery()) return;
      const [at, box] = await Promise.all([frame?.measure(), viewport?.()?.measure()]).catch(
        () => [],
      );
      if (stopped || id() !== ticket || !guard.needsRecovery()) return;
      if (
        (at && (at.bounds.size.height <= 0 || at.bounds.size.width <= 0)) ||
        (box && (box.bounds.size.height <= 0 || box.bounds.size.width <= 0)) ||
        (at &&
          box &&
          (at.pagePosition.y + at.bounds.size.height <= box.pagePosition.y ||
            at.pagePosition.y >= box.pagePosition.y + box.bounds.size.height ||
            at.pagePosition.x + at.bounds.size.width <= box.pagePosition.x ||
            at.pagePosition.x >= box.pagePosition.x + box.bounds.size.width))
      ) {
        clearTimeout(expiry);
        recovery.set(undefined);
        return;
      }
      if (seen || (at && box)) recovery.set(ticket);
    }, 5000);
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
        >
          {props.children}
        </View>
      </MessageScrollerNear>
    </MessageScrollerNear>
  );
}
