import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { AttachmentSchema, ImageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  downloadName,
  FileDownload,
  GUEST_FILES,
  MAX_FILE_BYTES,
  type StreamedFile,
  sendFile,
  Upload,
  validateFiles,
  validateMessage,
} from "./files.ts";

async function fails(action: () => unknown) {
  let rejected = false;
  try {
    await action();
  } catch {
    rejected = true;
  }
  expect(rejected).toBe(true);
}
test("attachments enforce count, name, per-file and total bounds", async () => {
  validateFiles([new File(["synthetic"], "example.txt")]);
  await fails(() => validateFiles([new File(["x"], "../example.txt")]));
  const file = (size: number) => ({ name: "example.txt", size }) as File;
  // The Node alone says when a file is too large for it.
  validateFiles([file(1024 ** 4)]);
  validateFiles(Array(16).fill(file(1)));
  await fails(() => validateFiles(Array(17).fill(file(1))));
  await fails(() => validateFiles([file(Number.NaN)]));
  validateFiles([file(MAX_FILE_BYTES)], GUEST_FILES);
  await fails(() => validateFiles([file(MAX_FILE_BYTES + 1)], GUEST_FILES));
  await fails(() => validateFiles(Array(5).fill(file(1)), GUEST_FILES));
  await fails(() => validateFiles(Array(3).fill(file(MAX_FILE_BYTES)), GUEST_FILES));
});
test("message validation counts UTF-8 bytes and permits attachment-only drafts", async () => {
  validateMessage("x".repeat(64 * 1024), []);
  validateMessage("", [new File(["sample"], "sample.txt")]);
  await fails(() => validateMessage(`${"x".repeat(64 * 1024 - 2)}\u4f60`, []));
  await fails(() => validateMessage(" ", []));
  await fails(() => validateMessage("text", [new File(["sample"], "../sample.txt")]));
});
test("file reads reject truncated and oversized streams and cancel on close", async () => {
  let size = 3;
  const bytes = new Uint8Array([1, 2, 3]);
  let cancelled = false;
  let pending = false;
  const download = new FileDownload({
    readBlob: async () => ({
      size,
      stream: new ReadableStream<Uint8Array>({
        start(c) {
          if (!pending) {
            c.enqueue(bytes);
            c.close();
          }
        },
        cancel() {
          cancelled = true;
        },
      }),
    }),
  } as unknown as Remote);
  expect(await download.read("file")).toEqual(bytes);
  size = 4;
  await fails(() => download.read("file"));
  size = 2;
  await fails(() => download.read("file"));
  size = MAX_FILE_BYTES + 1;
  pending = true;
  await fails(() => download.read("file"));
  expect(cancelled).toBe(true);
  size = 3;
  const read = download.read("file");
  await Promise.resolve();
  await fails(() => download.read("second"));
  download.close();
  await fails(() => read);
});

test("downloads only accept named blobs from the current transcript", async () => {
  const attachment = create(AttachmentSchema, {
    blob: "upload/synthetic",
    name: "example.txt",
    image: create(ImageSchema, { blob: "image/synthetic" }),
  });
  expect(downloadName([], [attachment], attachment.image!.blob)).toBe("example.txt");
  await fails(() => downloadName([], [attachment], "another/blob"));
  await fails(() => downloadName([], [], attachment.image!.blob));
  await fails(() =>
    downloadName([], [{ ...attachment, name: "../outside" }], attachment.image!.blob),
  );
});

const streamed = (chunk: (at: number) => Uint8Array): StreamedFile => ({
  name: "large.bin",
  type: "",
  size: 4,
  open(offset) {
    let at = offset;
    return new ReadableStream<Uint8Array>({
      pull(out) {
        if (at >= 4) return out.close();
        out.enqueue(chunk(at++));
      },
    });
  },
});
const drain = async (file: { open(offset: number): ReadableStream<Uint8Array> }, at = 0) => {
  const reader = file.open(at).getReader();
  const bytes: number[] = [];
  for (;;) {
    const { value, done } = await reader.read();
    if (done) return bytes;
    bytes.push(...value);
  }
};
test("a streamed upload says how far it is and goes on from where the Node was", async () => {
  const shares: number[] = [];
  let sent: number[] = [];
  const blob = await sendFile(
    streamed((at) => new Uint8Array([at])),
    async (file) => {
      if (!("open" in file)) throw new Error("not streamed");
      await drain(file);
      expect(shares.every((share) => share === 0)).toBe(true);
      sent = await drain(file, 2);
      return "upload/synthetic";
    },
    new Upload((_, share) => shares.push(share)),
  );
  expect(blob).toBe("upload/synthetic");
  expect(sent).toEqual([2, 3]);
  expect(shares.at(-1)).toBe(1);
  expect(shares).toContain(0.5);
});
test("a streamed upload fails in the file's own words, and stops when cancelled", async () => {
  const said = async (work: Promise<unknown>) => {
    try {
      await work;
      return "";
    } catch (cause) {
      return cause instanceof Error ? cause.message : String(cause);
    }
  };
  const connection = async (file: unknown) => {
    try {
      await drain(file as StreamedFile);
    } catch {
      throw new Error("the blob's source could not be read");
    }
    return "upload/synthetic";
  };
  const broken = streamed(() => {
    throw new Error("changed since it was attached");
  });
  expect(await said(sendFile(broken, connection, new Upload()))).toBe(
    "changed since it was attached",
  );
  const upload = new Upload();
  const stalled = said(
    sendFile(
      streamed(() => new Uint8Array([1])),
      () => new Promise(() => {}),
      upload,
    ),
  );
  upload.cancel();
  expect(await stalled).toBe("Upload cancelled.");
  expect(await said(sendFile(new File(["x"], "x.txt"), connection, upload))).toBe(
    "Upload cancelled.",
  );
});
