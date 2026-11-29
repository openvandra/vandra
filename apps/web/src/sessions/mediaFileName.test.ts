import { describe, expect, it } from "vitest";
import { mediaFileName } from "./mediaFileName.ts";

describe("mediaFileName", () => {
  it("keeps the file's own name but never a folder it names", () => {
    expect(mediaFileName({ name: "../../.ssh/clip.mp4", mediaType: "video/mp4" })).toBe("clip.mp4");
    expect(mediaFileName({ name: "C:\\shots\\a.png", mediaType: "image/png" })).toBe("a.png");
  });

  it("names one without a usable name by what it is", () => {
    expect(mediaFileName({ mediaType: "image/jpeg" })).toBe("image.jpg");
    expect(mediaFileName({ name: "..", mediaType: "video/quicktime" })).toBe("video.mov");
    expect(mediaFileName({ name: " \n", mediaType: "video/webm; codecs=vp9" })).toBe("video.webm");
    expect(mediaFileName({ mediaType: "image/vnd.weird+thing" })).toBe("image");
  });
});
