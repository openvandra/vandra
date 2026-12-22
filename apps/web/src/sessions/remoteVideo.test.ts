import { create } from "@bufbuild/protobuf";
import { BrowserVideoSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import { RemoteVideo, reopenAfter, stallAfter, type VideoClock, videoStep } from "./remoteVideo.ts";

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

describe("decoder backpressure", () => {
  it("requests a key frame and discards dependent pieces after a backlog", () => {
    const decoder = {
      decodeQueueSize: 0,
      state: "configured",
      configure: vi.fn(),
      decode: vi.fn(),
      reset: vi.fn(() => {
        decoder.decodeQueueSize = 0;
      }),
      close: vi.fn(),
    };
    vi.stubGlobal("document", { createElement: () => ({}) });
    vi.stubGlobal(
      "VideoDecoder",
      class {
        get decodeQueueSize() {
          return decoder.decodeQueueSize;
        }
        state = "configured";
        configure = decoder.configure;
        decode = decoder.decode;
        reset = decoder.reset;
        close = decoder.close;
      },
    );
    vi.stubGlobal(
      "EncodedVideoChunk",
      class {
        constructor(public chunk: unknown) {}
      },
    );
    try {
      const keyframe = vi.fn();
      const video = new RemoteVideo(vi.fn(), vi.fn(), keyframe);
      const key = create(BrowserVideoSchema, { ...piece(true), timestamp: 1n });
      video.piece(key);
      decoder.decodeQueueSize = 6;
      video.piece(create(BrowserVideoSchema, { ...piece(false), timestamp: 2n }));
      video.piece(create(BrowserVideoSchema, { ...piece(false), timestamp: 3n }));
      expect(decoder.reset).toHaveBeenCalledOnce();
      expect(keyframe).toHaveBeenCalledOnce();
      expect(decoder.decode).toHaveBeenCalledOnce();
      video.piece(key);
      expect(decoder.configure).toHaveBeenCalledTimes(2);
      expect(decoder.decode).toHaveBeenCalledTimes(2);
      video.close();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

// withDecoder runs body with a decoder whose pictures come when it says.
function withDecoder(
  body: (d: {
    output: (frame: VideoFrame) => void;
    reset: ReturnType<typeof vi.fn>;
    drawImage: ReturnType<typeof vi.fn>;
  }) => void,
) {
  let output: (frame: VideoFrame) => void = () => {};
  const reset = vi.fn();
  const drawImage = vi.fn();
  vi.stubGlobal("document", {
    createElement: () => ({ width: 0, height: 0, getContext: () => ({ drawImage }) }),
  });
  vi.stubGlobal(
    "VideoDecoder",
    class {
      decodeQueueSize = 0;
      state = "configured";
      constructor(init: { output: (frame: VideoFrame) => void }) {
        output = init.output;
      }
      configure() {}
      decode() {}
      reset = reset;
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
    body({ output: (f) => output(f), reset, drawImage });
  } finally {
    vi.unstubAllGlobals();
  }
}

function fakeClock() {
  const frames: (() => void)[] = [];
  const clock = {
    at: 0,
    shown: true,
    now: () => clock.at,
    frame: (draw: () => void) => frames.push(draw),
    cancel: () => {},
    visible: () => clock.shown,
    // tick runs the display frame.
    tick: () => {
      for (const draw of frames.splice(0)) draw();
    },
  };
  return clock satisfies VideoClock & { tick: () => void };
}

const picture = () => ({ displayWidth: 640, displayHeight: 480, close: vi.fn() });

describe("presentation", () => {
  it("draws only the newest picture a display frame and closes the rest", () => {
    withDecoder(({ output, drawImage }) => {
      const clock = fakeClock();
      const drawn = vi.fn();
      const video = new RemoteVideo(drawn, vi.fn(), vi.fn(), clock);
      video.piece(create(BrowserVideoSchema, { ...piece(true), timestamp: 1n }));
      const burst = [picture(), picture(), picture()];
      for (const f of burst) output(f as unknown as VideoFrame);
      expect(drawImage).not.toHaveBeenCalled();
      clock.tick();
      expect(drawImage).toHaveBeenCalledOnce();
      expect(drawImage.mock.calls[0]?.[0]).toBe(burst[2]);
      for (const f of burst) expect(f.close).toHaveBeenCalledOnce();
      expect(drawn).toHaveBeenCalledOnce();
      expect(video.stats).toMatchObject({ decoded: 3, drawn: 1, superseded: 2 });
      const last = picture();
      output(last as unknown as VideoFrame);
      video.close();
      expect(last.close).toHaveBeenCalledOnce();
    });
  });
});

describe("stall watchdog", () => {
  it("asks for a key piece, then reopens the view, while pieces come with no picture", () => {
    withDecoder(({ reset }) => {
      const clock = fakeClock();
      const failed = vi.fn();
      const keyframe = vi.fn();
      const video = new RemoteVideo(vi.fn(), failed, keyframe, clock);
      video.piece(create(BrowserVideoSchema, { ...piece(true), timestamp: 0n }));
      const deltaUntil = (ms: number) => {
        for (; clock.at < ms; clock.at += 100) {
          const timestamp = BigInt(clock.at);
          video.piece(create(BrowserVideoSchema, { ...piece(false), timestamp }));
        }
      };
      deltaUntil(stallAfter - 100);
      expect(keyframe).not.toHaveBeenCalled();
      deltaUntil(stallAfter + 100);
      expect(keyframe).toHaveBeenCalledOnce();
      expect(reset).toHaveBeenCalledOnce();
      // Its key piece does not come either: the view opens again, once.
      deltaUntil(stallAfter + reopenAfter + 500);
      expect(failed).toHaveBeenCalledOnce();
      expect(keyframe).toHaveBeenCalledOnce();
      expect(video.stats).toMatchObject({ stalls: 1, reopened: 1 });
    });
  });

  it("does not count time hidden, when nothing is drawn", () => {
    withDecoder(() => {
      const clock = fakeClock();
      clock.shown = false;
      const failed = vi.fn();
      const keyframe = vi.fn();
      const video = new RemoteVideo(vi.fn(), failed, keyframe, clock);
      for (; clock.at < 20000; clock.at += 100)
        video.piece(create(BrowserVideoSchema, { ...piece(clock.at === 0), timestamp: 1n }));
      expect(keyframe).not.toHaveBeenCalled();
      expect(failed).not.toHaveBeenCalled();
      video.close();
    });
  });
});
