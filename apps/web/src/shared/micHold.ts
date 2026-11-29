// A microphone takes a moment to open, on some devices seconds; once open
// it starts at once. MicHold keeps one open between takes: for a while
// after one ends, ahead of one about to start, or for as long as kept.
// While open, the system shows the microphone in use.

export type MicHoldDeps = {
  // open opens input ("" the default).
  open: (input: string) => Promise<MediaStream>;
  now?: () => number;
  setTimer?: (f: () => void, ms: number) => unknown;
  clearTimer?: (t: unknown) => void;
};

export type MicHold = {
  // take is input's stream for a take, opened if it is not, kept open
  // until done.
  take(input: string): Promise<MediaStream>;
  // done ends a take; the stream stays open lingerMs more.
  done(lingerMs: number): void;
  // warm opens input ahead of a take, for ms unless one starts.
  warm(input: string, ms: number): void;
  // keep holds input open until the returned function is called, after
  // which it lingers lingerMs.
  keep(input: string, lingerMs: number): () => void;
  // open is the input whose stream is open now, undefined while none is
  // (still opening counts as none).
  open(): string | undefined;
  // subscribe calls listener whenever open changes.
  subscribe(listener: () => void): () => void;
};

const live = (s: MediaStream) => s.getAudioTracks().some((t) => t.readyState === "live");
const stop = (s: MediaStream) => {
  for (const t of s.getTracks()) t.stop();
};

export function micHold({
  open,
  now = Date.now,
  setTimer = (f, ms) => setTimeout(f, ms),
  clearTimer = (t) => clearTimeout(t as ReturnType<typeof setTimeout>),
}: MicHoldDeps): MicHold {
  let held: { input: string; stream: Promise<MediaStream> } | undefined;
  // Takes under way and keepers: while any, it stays open.
  let users = 0;
  let closeAt = 0;
  let timer: unknown;
  let opened: string | undefined;
  const listeners = new Set<() => void>();
  const setOpened = (input: string | undefined) => {
    if (opened === input) return;
    opened = input;
    for (const l of listeners) l();
  };

  const close = () => {
    const h = held;
    held = undefined;
    closeAt = 0;
    setOpened(undefined);
    void h?.stream.then(stop, () => {});
  };
  // lingerFor keeps it open ms more, never less than already promised.
  const lingerFor = (ms: number) => {
    if (users > 0) return;
    closeAt = Math.max(closeAt, now() + ms);
    if (timer !== undefined) clearTimer(timer);
    timer = setTimer(
      () => {
        timer = undefined;
        if (users === 0) close();
      },
      Math.max(0, closeAt - now()),
    );
  };
  const stream = async (input: string): Promise<MediaStream> => {
    // Another input chosen: the one open is let go, even mid-take.
    if (held && held.input !== input) close();
    if (held) {
      const s = await held.stream.catch(() => undefined);
      if (s && live(s)) return s;
      held = undefined;
      setOpened(undefined);
    }
    const opening = open(input);
    held = { input, stream: opening };
    opening.then(
      () => {
        if (held?.stream === opening) setOpened(input);
      },
      () => {
        if (held?.stream === opening) held = undefined;
      },
    );
    return opening;
  };
  const use = async (input: string) => {
    users += 1;
    if (timer !== undefined) clearTimer(timer);
    timer = undefined;
    closeAt = 0;
    try {
      return await stream(input);
    } catch (e) {
      users -= 1;
      if (users === 0) close();
      throw e;
    }
  };
  const release = (lingerMs: number) => {
    users = Math.max(0, users - 1);
    if (users === 0) lingerFor(lingerMs);
  };

  return {
    take: use,
    done: release,
    warm(input, ms) {
      if (users > 0) return;
      stream(input).catch(() => {});
      lingerFor(ms);
    },
    keep(input, lingerMs) {
      let kept = true;
      use(input).catch(() => {
        kept = false;
      });
      return () => {
        if (!kept) return;
        kept = false;
        release(lingerMs);
      };
    },
    open: () => opened,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}
