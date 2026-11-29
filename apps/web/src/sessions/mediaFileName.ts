// Extensions for the media types whose subtype is not one.
const extensions: Record<string, string> = {
  "image/jpeg": "jpg",
  "image/svg+xml": "svg",
  "video/quicktime": "mov",
  "video/x-matroska": "mkv",
  "video/x-msvideo": "avi",
};

// extension is the usual one for mediaType, without its dot; "" where
// there is none to tell.
function extension(mediaType: string): string {
  const type = mediaType.split(";")[0]?.trim().toLowerCase() ?? "";
  const known = extensions[type];
  if (known) return known;
  const sub = type.split("/")[1] ?? "";
  return /^[a-z0-9]{1,8}$/.test(sub) ? sub : "";
}

// mediaFileName is what a picture or video is saved or copied as: its own
// name, without any folder, where it has one, or one made of what it is,
// "image.png" or "video.mp4".
export function mediaFileName(media: { name?: string | undefined; mediaType: string }): string {
  const own = (media.name ?? "")
    .split(/[/\\]/)
    .pop()
    // biome-ignore lint/suspicious/noControlCharactersInRegex: they are what it removes
    ?.replace(/[\u0000-\u001f\u007f-\u009f]/g, "")
    .trim();
  if (own && own !== "." && own !== "..") return own;
  const base = media.mediaType.toLowerCase().startsWith("video/") ? "video" : "image";
  const ext = extension(media.mediaType);
  return ext ? `${base}.${ext}` : base;
}
