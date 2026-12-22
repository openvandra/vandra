import { create } from "@bufbuild/protobuf";
import { BrowserVideoSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import {
  catchUp,
  keyWait,
  maxBacklog,
  RemoteVideo,
  reopenAfter,
  stallAfter,
  type VideoClock,
  videoStep,
} from "./remoteVideo.ts";

const piece = (key: boolean, w = 640, h = 480) => ({
  codec: "vp09.00.10.08",
  key,
  codedWidth: w,
  codedHeight: h,
});

describe("videoStep", () => {
  it("starts from a key piece only", () => {
    expect(videoStep(undefined, piece(false))).toEqual({ step: "drop" });
    expect(videoStep(undefined, piece(true))).toEqual({
      step: "configure",
      config: "vp09.00.10.08 640x480",
    });
    expect(videoStep("vp09.00.10.08 640x480", piece(false))).toEqual({ step: "decode" });
    expect(videoStep("vp09.00.10.08 640x480", piece(true))).toEqual({ step: "decode" });
  });

  it("takes a new size from its key piece, dropping pieces of it before", () => {
    const at = "vp09.00.10.08 640x480";
    expect(videoStep(at, piece(false, 800, 600))).toEqual({ step: "drop" });
    expect(videoStep(at, piece(true, 800, 600))).toEqual({
      step: "configure",
      config: "vp09.00.10.08 800x600",
    });
  });
});

// Decoder is a decoder whose pictures and errors come when a test says.
type Decoder = {
  output: (frame: VideoFrame) => void;
  error: (e: unknown) => void;
  queue: { size: number };
  reset: ReturnType<typeof vi.fn>;
  decode: ReturnType<typeof vi.fn>;
  drawImage: ReturnType<typeof vi.fn>;
  context: { ok: boolean };
};

// withDecoder runs body with a decoder whose pictures come when it says.
function withDecoder(body: (d: Decoder) => void) {
  const d: Decoder = {
    output: () => {},
    error: () => {},
    queue: { size: 0 },
    reset: vi.fn(),
    decode: vi.fn(),
    drawImage: vi.fn(),
    context: { ok: true },
  };
  vi.stubGlobal("document", {
    createElement: () => ({
      width: 0,
      height: 0,
      getContext: () => (d.context.ok ? { drawImage: d.drawImage } : null),
    }),
  });
  vi.stubGlobal(
    "VideoDecoder",
    class {
      state = "configured";
      constructor(init: { output: (frame: VideoFrame) => void; error: (e: unknown) => void }) {
        d.output = init.output;
        d.error = init.error;
      }
      get decodeQueueSize() {
        return d.queue.size;
      }
      configure() {}
      decode = d.decode;
      reset = d.reset;
      close() {}
    },
  );
  vi.stubGlobal(
    "EncodedVideoChunk",
    class {
      constructor(public chunk: unknown) {}
    },
  );
  try {
    body(d);
  } finally {
    vi.unstubAllGlobals();
  }
}

function fakeClock() {
  const frames = new Map<number, () => void>();
  let next = 0;
  const clock = {
    at: 0,
    now: () => clock.at,
    frame: (draw: () => void) => {
      frames.set(++next, draw);
      return next;
    },
    cancel: (id: number) => {
      frames.delete(id);
    },
    pending: () => frames.size,
    // tick runs the display frame.
    tick: () => {
      const due = [...frames.values()];
      frames.clear();
      for (const draw of due) draw();
    },
  };
  return clock satisfies VideoClock & { tick: () => void };
}

const picture = () => ({ displayWidth: 640, displayHeight: 480, close: vi.fn() });
const video = (key: boolean, at = 0) =>
  create(BrowserVideoSchema, { ...piece(key), timestamp: BigInt(at) });

// watched is a video that drew its first picture at 0 and is watched.
function watched(d: Decoder) {
  const clock = fakeClock();
  const failed = vi.fn();
  const keyframe = vi.fn();
  const v = new RemoteVideo(vi.fn(), failed, keyframe, clock);
  v.piece(video(true));
  d.output(picture() as unknown as VideoFrame);
  clock.tick();
  // every sends a piece each step ms until ms, drawing each when draws.
  const every = (step: number, ms: number, key = () => false, draws = false) => {
    for (clock.at += step; clock.at <= ms; clock.at += step) {
      v.piece(video(key(), clock.at));
      if (draws) {
        d.output(picture() as unknown as VideoFrame);
        clock.tick();
      }
    }
    clock.at -= step;
  };
  return { v, clock, failed, keyframe, every };
}

describe("presentation", () => {
  it("draws only the newest picture a display frame and closes the rest", () => {
    withDecoder((d) => {
      const { drawImage } = d;
      const clock = fakeClock();
      const drawn = vi.fn();
      const v = new RemoteVideo(drawn, vi.fn(), vi.fn(), clock);
      v.piece(video(true));
      const burst = [picture(), picture(), picture()];
      for (const f of burst) d.output(f as unknown as VideoFrame);
      expect(drawImage).not.toHaveBeenCalled();
      clock.tick();
      expect(drawImage).toHaveBeenCalledOnce();
      expect(drawImage.mock.calls[0]?.[0]).toBe(burst[2]);
      for (const f of burst) expect(f.close).toHaveBeenCalledOnce();
      expect(drawn).toHaveBeenCalledOnce();
      expect(v.stats).toMatchObject({ decoded: 3, drawn: 1, superseded: 2 });
    });
  });

  it("closed, draws nothing more and closes pictures that come after", () => {
    withDecoder((d) => {
      const { drawImage } = d;
      const clock = fakeClock();
      const v = new RemoteVideo(vi.fn(), vi.fn(), vi.fn(), clock);
      v.piece(video(true));
      const waiting = picture();
      d.output(waiting as unknown as VideoFrame);
      v.close();
      expect(clock.pending()).toBe(0);
      expect(waiting.close).toHaveBeenCalledOnce();
      const late = picture();
      d.output(late as unknown as VideoFrame);
      clock.tick();
      expect(late.close).toHaveBeenCalledOnce();
      expect(drawImage).not.toHaveBeenCalled();
    });
  });

  it("does not count a picture it could not draw, and closes it", () => {
    withDecoder((d) => {
      d.context.ok = false;
      const clock = fakeClock();
      const drawn = vi.fn();
      const v = new RemoteVideo(drawn, vi.fn(), vi.fn(), clock);
      v.piece(video(true));
      const f = picture();
      d.output(f as unknown as VideoFrame);
      clock.tick();
      expect(f.close).toHaveBeenCalledOnce();
      expect(drawn).not.toHaveBeenCalled();
      expect(v.stats.drawn).toBe(0);
    });
  });

  it("counts the decoder's errors with their reason", () => {
    withDecoder((d) => {
      const failed = vi.fn();
      const v = new RemoteVideo(vi.fn(), failed, vi.fn(), fakeClock());
      v.piece(video(true));
      d.error(new DOMException("bad bitstream", "EncodingError"));
      expect(failed).toHaveBeenCalledOnce();
      expect(v.stats).toMatchObject({ errors: 1, lastError: "EncodingError: bad bitstream" });
    });
  });
});

describe("decoder backlog", () => {
  it("catches up a burst, decoding every piece and drawing only the newest", () => {
    withDecoder((d) => {
      const { v, clock, keyframe } = watched(d);
      // What a lost packet held back comes at once, faster than decoded.
      for (let i = 1; i <= 20; i++) {
        d.queue.size = i;
        v.piece(video(false, i));
      }
      clock.at += catchUp - 100;
      v.piece(video(false, 21));
      d.queue.size = 0;
      v.piece(video(false, 22));
      expect(keyframe).not.toHaveBeenCalled();
      expect(d.reset).not.toHaveBeenCalled();
      // The key piece before, and every piece of the burst.
      expect(d.decode).toHaveBeenCalledTimes(23);
      for (let i = 0; i < 5; i++) d.output(picture() as unknown as VideoFrame);
      clock.tick();
      expect(d.drawImage).toHaveBeenCalledTimes(2);
      expect(v.stats.backlogs).toBe(0);
    });
  });

  it("drops a backlog that lasts, or grows too long, for a key piece", () => {
    withDecoder((d) => {
      const { v, keyframe, every } = watched(d);
      d.queue.size = 10;
      every(100, catchUp);
      expect(keyframe).not.toHaveBeenCalled();
      every(100, catchUp + 100);
      expect(keyframe).toHaveBeenCalledOnce();
      expect(d.reset).toHaveBeenCalledOnce();
      d.queue.size = 0;
      // Pieces that depend on what was dropped are of no use.
      const decoded = d.decode.mock.calls.length;
      every(100, catchUp + 300);
      expect(d.decode).toHaveBeenCalledTimes(decoded);
      every(100, catchUp + 400, () => true);
      expect(d.decode).toHaveBeenCalledTimes(decoded + 1);
      // Too long a queue is not waited out.
      d.queue.size = maxBacklog;
      every(100, catchUp + 500);
      expect(keyframe).toHaveBeenCalledTimes(2);
      expect(v.stats.backlogs).toBe(2);
    });
  });
});

describe("stall watchdog", () => {
  it("waits for a key piece behind a slow link, however long the pieces before it", () => {
    withDecoder((d) => {
      const { clock, failed, keyframe, every } = watched(d);
      // A backlog past bounds: the queue is dropped and a key piece asked for, once.
      d.queue.size = maxBacklog;
      every(100, 100);
      d.queue.size = 0;
      expect(keyframe).toHaveBeenCalledOnce();
      // The link still holds 8 s of pieces before the key piece.
      every(100, 8100);
      expect(failed).not.toHaveBeenCalled();
      every(100, 8300, () => clock.at === 8200, true);
      expect(failed).not.toHaveBeenCalled();
      expect(keyframe).toHaveBeenCalledOnce();
    });
  });

  it("asks for a key piece, then reopens, when pieces it decodes bring no picture", () => {
    withDecoder((d) => {
      const { v, clock, failed, keyframe, every } = watched(d);
      every(100, stallAfter);
      expect(keyframe).not.toHaveBeenCalled();
      every(100, stallAfter + 100);
      expect(keyframe).toHaveBeenCalledOnce();
      expect(d.reset).toHaveBeenCalledOnce();
      // Its key piece comes a second later and has its time to be drawn.
      const asked = clock.at;
      every(100, asked + 1000);
      every(100, asked + 1100, () => true);
      expect(failed).not.toHaveBeenCalled();
      every(100, asked + 1100 + reopenAfter - 100);
      expect(failed).not.toHaveBeenCalled();
      every(100, asked + 1100 + reopenAfter + 100);
      expect(failed).toHaveBeenCalledOnce();
      expect(keyframe).toHaveBeenCalledOnce();
      expect(v.stats).toMatchObject({ stalls: 1, reopened: 1 });
    });
  });

  it("asks for a key piece when the pieces that come cannot be decoded", () => {
    withDecoder((d) => {
      const { v, clock, failed, keyframe } = watched(d);
      // A new size whose key piece was lost: its pieces are of no use.
      for (clock.at = 100; clock.at <= stallAfter + 100; clock.at += 100)
        v.piece(create(BrowserVideoSchema, { ...piece(false, 800, 600), timestamp: 1n }));
      expect(keyframe).toHaveBeenCalledOnce();
      expect(failed).not.toHaveBeenCalled();
    });
  });

  it("gives up on a key piece that never comes", () => {
    withDecoder((d) => {
      const { clock, failed, every } = watched(d);
      d.queue.size = maxBacklog;
      every(100, 100);
      d.queue.size = 0;
      const asked = clock.at;
      every(100, asked + keyWait - 100);
      expect(failed).not.toHaveBeenCalled();
      every(100, asked + keyWait + 100);
      expect(failed).toHaveBeenCalledOnce();
    });
  });

  it("waits anew for a key piece asked for before no one looked", () => {
    withDecoder((d) => {
      const { v, clock, failed, keyframe, every } = watched(d);
      d.queue.size = maxBacklog;
      every(100, 100);
      d.queue.size = 0;
      expect(keyframe).toHaveBeenCalledOnce();
      v.watch(false);
      every(100, 2 * keyWait);
      expect(failed).not.toHaveBeenCalled();
      // The time hidden is longer than the wait, and none of it counts.
      v.watch(true);
      const back = clock.at;
      every(100, back + keyWait - 100);
      expect(failed).not.toHaveBeenCalled();
      every(100, back + keyWait + 100);
      expect(failed).toHaveBeenCalledOnce();
      expect(keyframe).toHaveBeenCalledOnce();
    });
  });

  it("is not stuck on a still page: a picture a second, or one after long", () => {
    withDecoder((d) => {
      const { clock, failed, keyframe, every } = watched(d);
      every(1000, 30000, () => false, true);
      clock.at += 120000;
      every(100, clock.at + 100, () => false, true);
      expect(keyframe).not.toHaveBeenCalled();
      expect(failed).not.toHaveBeenCalled();
    });
  });

  it("does not time while no one looks, and times anew once someone does", () => {
    withDecoder((d) => {
      const { v, clock, failed, keyframe, every } = watched(d);
      every(100, 4000);
      v.watch(false);
      every(100, 30000);
      expect(keyframe).not.toHaveBeenCalled();
      expect(failed).not.toHaveBeenCalled();
      // Looked at again with nothing between: no time from before counts.
      v.watch(true);
      const back = clock.at;
      every(100, back + stallAfter - 100);
      expect(keyframe).not.toHaveBeenCalled();
      every(100, back + stallAfter + 100);
      expect(keyframe).toHaveBeenCalledOnce();
      expect(failed).not.toHaveBeenCalled();
    });
  });
});
