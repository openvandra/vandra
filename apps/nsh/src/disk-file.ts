import { DiskFiles } from "vandra-mobile";
import { fileName, HELD_FILE_BYTES, type StreamedFile } from "./client/files.ts";

// What one read asks for, and what keywire takes at once.
const READ = 1024 * 1024;
const PIECE = 64 * 1024;

const reason = (cause: unknown) => (cause instanceof Error ? cause.message : String(cause));

/** The Mac's own dialog, which gives paths: a large file is never held whole. */
export const filePanel = {
  async pick(limit: number): Promise<(File | StreamedFile)[]> {
    const paths = await DiskFiles.choose();
    if (paths.length > limit) throw new Error(`Attach at most ${limit} files.`);
    const files: (File | StreamedFile)[] = [];
    for (const path of paths) files.push(await diskFile(path, ""));
    return files;
  },
};

/** The file at a path the user chose: held when small, read as it is sent when not. */
export async function diskFile(
  path: string,
  type: string,
  held = HELD_FILE_BYTES,
): Promise<File | StreamedFile> {
  const name = fileName(path.slice(path.lastIndexOf("/") + 1));
  const failed = (cause: unknown) => {
    const why = reason(cause);
    if (/\bfolder\b/.test(why))
      return new Error(`"${name}" is a folder. Attach the files in it instead.`);
    if (/\bspecial\b/.test(why)) return new Error(`"${name}" is a link or not a regular file.`);
    if (/\bchanged\b/.test(why))
      return new Error(`"${name}" changed since it was attached. Attach it again.`);
    return new Error(
      `Cannot read "${name}". It may have moved, or Vandra may not open its folder.`,
    );
  };
  const was = await DiskFiles.stat(path).catch((cause) => {
    throw failed(cause);
  });
  const size = was[0];
  const read = (offset: number) =>
    DiskFiles.read(path, offset, Math.min(READ, size - offset), was).catch((cause) => {
      throw failed(cause);
    });
  if (size <= held) {
    const pieces: Uint8Array<ArrayBuffer>[] = [];
    for (let at = 0; at < size; at += READ) pieces.push(new Uint8Array(await read(at)));
    return new File(pieces, name, { type });
  }
  return {
    name,
    type,
    size,
    preview: (await DiskFiles.previews()) ? () => DiskFiles.preview(path, was) : undefined,
    open(offset) {
      let at = offset;
      let rest = new Uint8Array(0);
      return new ReadableStream<Uint8Array>(
        {
          async pull(out) {
            if (!rest.length) {
              if (at >= size) return out.close();
              rest = new Uint8Array(await read(at));
              at += rest.length;
            }
            out.enqueue(rest.slice(0, PIECE));
            rest = rest.subarray(PIECE);
          },
        },
        { highWaterMark: 0 },
      );
    },
  };
}
