import { create } from "@bufbuild/protobuf";
import { BrowserVideoSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import { RemoteVideo, videoStep } from "./remoteVideo.ts";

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
