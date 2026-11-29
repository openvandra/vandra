import { create } from "@bufbuild/protobuf";
import { AgentSchema, SessionSchema, SessionState } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { compactAction } from "./compact.ts";

describe("compactAction", () => {
  const agent = create(AgentSchema, { compact: true });
  const session = create(SessionSchema, { native: "conversation", state: SessionState.IDLE });

  it("enables compact for an idle session with context and a capable agent", () => {
    expect(compactAction(session, agent)).toEqual({ visible: true, enabled: true });
  });

  it("hides compact without a capable agent or context", () => {
    for (const a of [undefined, create(AgentSchema)]) {
      expect(compactAction(session, a)).toEqual({ visible: false, enabled: false });
    }
    expect(compactAction({ ...session, native: "" }, agent)).toEqual({
      visible: false,
      enabled: false,
    });
  });

  it.each([SessionState.RUNNING, SessionState.CANCELLING])(
    "keeps compact enabled in state %s, where it queues",
    (state) => {
      expect(compactAction({ ...session, state }, agent)).toEqual({
        visible: true,
        enabled: true,
      });
    },
  );
});
