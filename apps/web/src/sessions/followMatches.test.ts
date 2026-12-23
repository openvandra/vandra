import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { TranscriptFindSchema, TranscriptMatchSchema } from "@vandra/app";
import { expect, test, vi } from "vitest";
import { followMatches } from "./followMatches.ts";

test("streaming updates neither starve nor overlap scans, and a closed search ignores its reply", async () => {
  vi.useFakeTimers();
  try {
    const first = Promise.withResolvers<Uint8Array>();
    const next = Promise.withResolvers<Uint8Array>();
    const query = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(next.promise);
    const show = vi.fn();
    const search = followMatches(
      { query },
      { session: "s", text: "sample", index: 3n, item: "" },
      show,
    );
    for (let i = 0; i < 20; i++) {
      search.refresh();
      await vi.advanceTimersByTimeAsync(100);
    }
    expect(query).toHaveBeenCalledTimes(1);
    const reply = toBinary(
      TranscriptMatchSchema,
      create(TranscriptMatchSchema, { total: 4n, index: 3n, item: "later", occurrence: 1 }),
    );
    first.resolve(reply);
    await vi.advanceTimersByTimeAsync(1000);
    expect(query).toHaveBeenCalledTimes(2);
    expect(show).toHaveBeenCalledWith(expect.objectContaining({ total: 4n }));
    const follow = fromBinary(TranscriptFindSchema, query.mock.calls[1]![1]);
    expect(follow).toMatchObject({ item: "later", occurrence: 1, index: 0n });
    search.refresh();
    search.close();
    expect(query.mock.calls[1]![2].signal.aborted).toBe(true);
    next.resolve(reply);
    await vi.advanceTimersByTimeAsync(1000);
    expect(show).toHaveBeenCalledTimes(1);
    expect(query).toHaveBeenCalledTimes(2);
  } finally {
    vi.useRealTimers();
  }
});
