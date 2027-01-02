import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  AttachmentSchema,
  ImageSchema,
  ItemSchema,
  ToolCallSchema,
  ToolResultSchema,
  TurnSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  currentEpochTurnAttachments,
  downloadName,
  FileDownload,
  GUEST_FILES,
  guestBlobPrefix,
  guestDownloadName,
  hasDownloadableBlob,
  hasGuestAuthorizedBlob,
  hasGuestStructuredImage,
  MAX_FILE_BYTES,
  MAX_TEXT_PREVIEW_BYTES,
  ownerSessionAttachments,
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
  expect(hasDownloadableBlob([], [attachment], attachment.image!.blob)).toBe(true);
  expect(hasDownloadableBlob([], [attachment], "another/blob")).toBe(false);
  expect(
    hasDownloadableBlob([], [{ ...attachment, name: "../outside" }], attachment.image!.blob),
  ).toBe(false);
});

test("ownerSessionAttachments includes active current-epoch turn attachments and rejects old, rewound, or dismissed turns", () => {
  const currentEpoch = new Uint8Array([1]);
  const oldEpoch = new Uint8Array([2]);
  const activePicture = create(AttachmentSchema, {
    blob: "upload/active",
    name: "prompt.png",
    image: create(ImageSchema, { blob: "image/sample/turn/1/0", mediaType: "image/png" }),
  });
  const oldPicture = create(AttachmentSchema, {
    blob: "upload/old",
    name: "old.png",
    image: create(ImageSchema, { blob: "image/sample/turn/0/0", mediaType: "image/png" }),
  });
  const rewoundPicture = create(AttachmentSchema, {
    blob: "upload/rewound",
    name: "rewound.png",
    image: create(ImageSchema, { blob: "image/sample/turn/2/0", mediaType: "image/png" }),
  });
  const dismissedPicture = create(AttachmentSchema, {
    blob: "upload/dismissed",
    name: "dismissed.png",
    image: create(ImageSchema, { blob: "image/sample/turn/3/0", mediaType: "image/png" }),
  });
  const turns = [
    create(TurnSchema, {
      id: "1",
      start: 0n,
      startedMs: 1000n,
      epoch: currentEpoch,
      attachments: [activePicture],
    }),
    create(TurnSchema, {
      id: "0",
      start: 0n,
      startedMs: 500n,
      epoch: oldEpoch,
      attachments: [oldPicture],
    }),
    create(TurnSchema, {
      id: "2",
      start: 1n,
      startedMs: 2000n,
      epoch: currentEpoch,
      rewound: true,
      attachments: [rewoundPicture],
    }),
    create(TurnSchema, {
      id: "3",
      start: 2n,
      startedMs: 3000n,
      epoch: currentEpoch,
      dismissed: true,
      attachments: [dismissedPicture],
    }),
  ];

  // Picture-only prompt has no items or matched attachments, only active current-epoch turns.
  const ownerFiles = ownerSessionAttachments({
    attachments: {},
    turnRecords: turns,
    transcriptEpoch: currentEpoch,
  });
  expect(hasDownloadableBlob([], ownerFiles, activePicture.image!.blob)).toBe(true);
  expect(downloadName([], ownerFiles, activePicture.image!.blob)).toBe("prompt.png");
  for (const denied of [oldPicture, rewoundPicture, dismissedPicture]) {
    expect(hasDownloadableBlob([], ownerFiles, denied.image!.blob)).toBe(false);
  }
  // Empty transcript epoch never matches turns, even with an empty turn epoch.
  expect(
    currentEpochTurnAttachments(
      [create(TurnSchema, { id: "4", epoch: new Uint8Array(), attachments: [activePicture] })],
      new Uint8Array(),
    ),
  ).toEqual([]);
  // A running first turn (start 0, empty epoch before end) matches once the transcript has an epoch.
  expect(
    currentEpochTurnAttachments(
      [
        create(TurnSchema, {
          id: "0001",
          start: 0n,
          startedMs: 100n,
          epoch: new Uint8Array(),
          attachments: [activePicture],
        }),
        create(TurnSchema, {
          id: "0000",
          start: 0n,
          startedMs: 50n,
          epoch: new Uint8Array(),
          outcome: {},
          attachments: [oldPicture],
        }),
      ],
      currentEpoch,
    ),
  ).toEqual([activePicture]);
});

test("guest downloads authorize only structured share-prefixed blobs and reject file_show JSON", () => {
  const sid = "01020304";
  const prefix = guestBlobPrefix(sid);
  const structuredUser = `${prefix}image/s/user/0`;
  const structuredTool = `${prefix}image/s/tool/0`;
  const shownRaw = "image/s/shown/0000000000000001/0";
  const shownPrefixed = `${prefix}image/s/shown/0000000000000001/1`;
  const otherShare = "share/deadbeef/image/s/user/0";

  const items = [
    create(ItemSchema, {
      id: "u1",
      kind: {
        case: "user",
        value: {
          text: "photo",
          images: [create(ImageSchema, { blob: structuredUser, mediaType: "image/png" })],
        },
      },
    }),
    create(ItemSchema, {
      id: "tc1",
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, { callId: "c1", tool: "file_show" }),
      },
    }),
    create(ItemSchema, {
      id: "tr1",
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, {
          callId: "c1",
          images: [create(ImageSchema, { blob: structuredTool, mediaType: "image/webp" })],
          output: JSON.stringify({
            shown: [
              { blob: shownRaw, name: "notes.txt", type: "text/plain", size: 12 },
              { blob: shownPrefixed, name: "secret.md", type: "text/markdown", size: 12 },
            ],
          }),
        }),
      },
    }),
  ];
  const attachment = create(AttachmentSchema, {
    blob: `${prefix}upload/1`,
    name: "diagram.png",
    image: create(ImageSchema, { blob: `${prefix}image/s/turn/0`, mediaType: "image/png" }),
  });

  expect(guestDownloadName(items, [attachment], sid, attachment.image!.blob)).toBe("diagram.png");
  expect(guestDownloadName(items, [], sid, structuredUser)).toBe("image.png");
  expect(guestDownloadName(items, [], sid, structuredTool)).toBe("image.webp");
  expect(hasGuestAuthorizedBlob(items, [], sid, structuredUser)).toBe(true);
  expect(hasGuestStructuredImage(items, [], sid, structuredUser)).toBe(true);
  expect(hasGuestStructuredImage(items, [], sid, structuredTool)).toBe(true);
  expect(hasGuestStructuredImage(items, [attachment], sid, attachment.image!.blob)).toBe(true);

  // Raw file_show JSON blobs (even if crafted with share prefix) and foreign shares are rejected.
  for (const denied of [shownRaw, shownPrefixed, otherShare, "image/s/user/0"]) {
    expect(hasGuestAuthorizedBlob(items, [attachment], sid, denied)).toBe(false);
    expect(hasGuestStructuredImage(items, [attachment], sid, denied)).toBe(false);
    expect(() => guestDownloadName(items, [attachment], sid, denied)).toThrow(
      "This file is not in the open conversation.",
    );
  }
  // An invalid download filename blocks download without revoking structured image read access.
  expect(
    hasGuestAuthorizedBlob(
      items,
      [{ ...attachment, name: "../bad.png" }],
      sid,
      attachment.image!.blob,
    ),
  ).toBe(false);
  expect(
    hasGuestStructuredImage(
      items,
      [{ ...attachment, name: "../bad.png" }],
      sid,
      attachment.image!.blob,
    ),
  ).toBe(true);
});

test("file reads enforce preview bounds, clamp oversize limits, and support abort", async () => {
  const seenMaxSizes: number[] = [];
  let cancelled = false;
  let hold = false;
  const download = new FileDownload({
    readBlob: async (_blob: string, opts?: { maxSize?: number }) => {
      seenMaxSizes.push(opts?.maxSize ?? 0);
      return {
        size: hold ? 4 : 3,
        stream: new ReadableStream<Uint8Array>({
          start(c) {
            if (!hold) {
              c.enqueue(new Uint8Array([1, 2, 3]));
              c.close();
            }
          },
          cancel() {
            cancelled = true;
          },
        }),
      };
    },
  } as unknown as Remote);

  // Tighter maxSize is enforced and oversized maxSize is clamped to MAX_FILE_BYTES.
  expect(await download.read("small", { maxSize: MAX_TEXT_PREVIEW_BYTES })).toEqual(
    new Uint8Array([1, 2, 3]),
  );
  expect(seenMaxSizes[0]).toBe(MAX_TEXT_PREVIEW_BYTES);

  await fails(() => download.read("too-big-for-preview", { maxSize: 2 }));
  expect(seenMaxSizes[1]).toBe(2);

  expect(await download.read("clamped", { maxSize: MAX_FILE_BYTES * 4 })).toEqual(
    new Uint8Array([1, 2, 3]),
  );
  expect(seenMaxSizes[2]).toBe(MAX_FILE_BYTES);

  // Per-read AbortSignal cancels the stream without closing FileDownload for later reads.
  hold = true;
  const ac = new AbortController();
  const pending = download.read("aborted", { signal: ac.signal });
  await Promise.resolve();
  ac.abort();
  await fails(() => pending);
  expect(cancelled).toBe(true);

  hold = false;
  expect(await download.read("after-abort")).toEqual(new Uint8Array([1, 2, 3]));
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
