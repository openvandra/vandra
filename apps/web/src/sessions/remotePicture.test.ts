import { create } from "@bufbuild/protobuf";
import { BrowserFrameSchema, BrowserVideoSchema } from "@vandra/app";
import { describe, expect, it, vi } from "vitest";
import type { BrowserRemote } from "@/components/browser";
import { type PictureVideo, RemotePicture } from "./remotePicture.ts";

// fakeVideo is a video whose first picture is drawn when a test says.
function fakeVideo() {
  type Made = PictureVideo & { close: ReturnType<typeof vi.fn> };
  const made: { drawn: () => void; video: Made }[] = [];
  const make = (drawn: () => void) => {
    const video = {
      canvas: {} as HTMLCanvasElement,
      piece: vi.fn(),
      watch: vi.fn(),
      close: vi.fn(),
    };
    made.push({ drawn, video });
    return video;
  };
  return { made, make };
}

const piece = () =>
  create(BrowserVideoSchema, {
    codec: "vp09.00.10.08",
    key: true,
    codedWidth: 640,
    codedHeight: 480,
    width: 640,
    height: 480,
  });

describe("RemotePicture", () => {
  it("ends the video when frames come, so its late picture does not cover them", () => {
    const remote: BrowserRemote = {};
    const show = vi.fn();
    const { made, make } = fakeVideo();
    const picture = new RemotePicture(remote, show, vi.fn(), vi.fn(), make);
    picture.video(piece());
    const old = made[0];
    if (!old) throw new Error("no video made");
    const jpegFrame = { jpeg: new Uint8Array([1]), width: 640, height: 480 };
    picture.frame(create(BrowserFrameSchema, jpegFrame));
    expect(old.video.close).toHaveBeenCalledOnce();
    const jpeg = remote.frame;
    expect(jpeg?.src).toBeDefined();
    // The video's picture, decoded before, is drawn after.
    old.drawn();
    expect(remote.frame).toBe(jpeg);
    // Video again starts a new one.
    picture.video(piece());
    expect(made).toHaveLength(2);
    picture.close();
  });

  it("tells the video whether anyone looks, from its start", () => {
    const { made, make } = fakeVideo();
    const picture = new RemotePicture({}, vi.fn(), vi.fn(), vi.fn(), make);
    picture.watch(false);
    picture.video(piece());
    expect(made[0]?.video.watch).toHaveBeenLastCalledWith(false);
    picture.watch(true);
    expect(made[0]?.video.watch).toHaveBeenLastCalledWith(true);
    picture.close();
  });
});
