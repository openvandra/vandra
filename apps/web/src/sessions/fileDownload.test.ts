import { type BlobRead, Failure, type ReadBlobOptions } from "@openvandra/keywire/state";
import { describe, expect, it } from "vitest";
import { download, type FileSink } from "./fileDownload.ts";

const digest = new Uint8Array(32).fill(7);

// reads serves a blob of chunks, each attempt from the offset asked; the
// attempts in cut end after that many chunks, or fail as given.
function reads(chunks: Uint8Array[], cut: (number | Failure)[]) {
  const asked: ReadBlobOptions[] = [];
  const cancelled = { n: 0 };
  const size = chunks.reduce((n, c) => n + c.length, 0);
  return {
    asked,
    cancelled,
    client: {
      async readBlob(_name: string, opts: ReadBlobOptions = {}): Promise<BlobRead> {
        asked.push(opts);
        const at = cut.shift();
        if (at instanceof Failure) throw at;
        const from = opts.from?.offset ?? 0;
        let i = 0;
        for (let o = 0; o < from; o += chunks[i]?.length ?? 1) i++;
        let sent = 0;
        const stream = new ReadableStream<Uint8Array>({
          pull(c) {
            if (at !== undefined && sent === at) return c.error(new Error("cut"));
            const next = chunks[i++];
            if (!next) return c.close();
            sent++;
            c.enqueue(next);
          },
          cancel() {
            cancelled.n++;
          },
        });
        return { size, digest, from, stream };
      },
    },
  };
}

function sink() {
  const s = {
    writes: [] as Uint8Array[],
    closed: false,
    aborted: false,
    async write(c: Uint8Array) {
      s.writes.push(c);
    },
    async close() {
      s.closed = true;
    },
    async abort() {
      s.aborted = true;
    },
  };
  return s satisfies FileSink;
}

const chunk = (n: number) => new Uint8Array(4).fill(n);

describe("download", () => {
  it("writes a file chunk by chunk and takes a cut read up where it ended", async () => {
    const chunks = [chunk(1), chunk(2), chunk(3), chunk(4)];
    const { client, asked } = reads(chunks, [2]);
    const s = sink();
    const told: number[] = [];
    await download(client, "image/s/shown/t/0", 16, s, (n) => told.push(n));
    expect(s.writes).toEqual(chunks);
    expect(s.closed).toBe(true);
    expect(asked[1]).toMatchObject({ from: { offset: 8, digest } });
    expect(told).toEqual([4, 8, 12, 16]);
  });

  it("gives up on a file the Node no longer has, and lets go of what it wrote", async () => {
    const { client } = reads([chunk(1), chunk(2)], [1, new Failure("not_found", "gone")]);
    const s = sink();
    await expect(download(client, "image/s/shown/t/0", 8, s, () => {})).rejects.toThrow("gone");
    expect(s.aborted).toBe(true);
    expect(s.closed).toBe(false);
  });

  it("lets go of the read, and reads no more, when the file cannot be written", async () => {
    const { client, asked, cancelled } = reads([chunk(1), chunk(2), chunk(3)], []);
    const s = sink();
    s.write = async () => {
      throw new Error("disk full");
    };
    await expect(download(client, "image/s/shown/t/0", 12, s, () => {})).rejects.toThrow(
      "disk full",
    );
    expect(asked.length).toBe(1);
    expect(cancelled.n).toBe(1);
    expect(s.aborted).toBe(true);
  });

  it("stops when asked", async () => {
    const { client } = reads([chunk(1), chunk(2), chunk(3)], []);
    const s = sink();
    const stop = new AbortController();
    const p = download(client, "image/s/shown/t/0", 12, s, () => stop.abort(), stop.signal);
    await expect(p).rejects.toThrow();
    expect(s.aborted).toBe(true);
    expect(s.writes.length).toBe(1);
  });

  it("reads again after a prepare whose end was lost, then prepares again, a few times", async () => {
    const unprepared = () => new Failure("unprepared", "not yet");
    // Prepared, though how it ended was lost: the read tells.
    const { client } = reads([chunk(1)], [unprepared()]);
    const s = sink();
    let prepares = 0;
    await download(
      client,
      "image/s/shown/t/0",
      4,
      s,
      () => {},
      undefined,
      async () => {
        prepares++;
        return "lost";
      },
    );
    expect(s.writes).toEqual([chunk(1)]);
    expect(prepares).toBe(1);

    // Never prepared: asked a few times, then failed, to be asked again.
    const never = reads([chunk(1)], [unprepared(), unprepared(), unprepared(), unprepared()]);
    const t = sink();
    prepares = 0;
    await expect(
      download(
        never.client,
        "image/s/shown/t/0",
        4,
        t,
        () => {},
        undefined,
        async () => {
          prepares++;
          return "lost";
        },
      ),
    ).rejects.toMatchObject({ code: "failed" });
    expect(prepares).toBe(3);
    expect(t.aborted).toBe(true);
  });
});
