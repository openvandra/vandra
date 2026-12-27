import { create } from "@bufbuild/protobuf";
import { SessionSchema, SessionState, TurnSchema, TurnStatus, turnId } from "@vandra/app";
import { expect, test } from "nsh/test";
import { failedTurn } from "./turnFailure.ts";

test("failed turn attribution uses the matching durable record even with no transcript", () => {
  const session = create(SessionSchema, {
    turns: 2n,
    state: SessionState.IDLE,
    lastTurn: { status: TurnStatus.FAILED, error: "Unavailable" },
  });
  const epoch = new Uint8Array([1]);
  const turn = create(TurnSchema, { id: turnId(2n), epoch, via: { agent: "example" } });
  expect(failedTurn(session, [turn], epoch)?.via?.agent).toBe("example");
  expect(failedTurn(session, [turn], new Uint8Array([2]))?.via).toBeUndefined();
  expect(failedTurn(session, [{ ...turn, rewound: true }], epoch)?.via).toBeUndefined();
  expect(failedTurn({ ...session, state: SessionState.RUNNING }, [turn], epoch)).toBeUndefined();
  expect(failedTurn({ ...session, lastTurn: undefined }, [turn], epoch)).toBeUndefined();
});
