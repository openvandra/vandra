import { describe, expect, it } from "vitest";
import { videoStep } from "./remoteVideo.ts";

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
