import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ReachSchema, ShareInvitationSchema } from "@vandra/app";
import { cleanup, mount, Storage } from "nsh";
import { Window } from "nsh/desktop";
import type { NativeClient, Snapshot } from "./src/client/client.ts";
import { SharingClient } from "./src/client/sharing.ts";
import { answering } from "./src/fixture-remote.ts";
import { ShareConversation } from "./src/Sharing.tsx";

mount(() => {
  const sharing = new SharingClient();
  let calls = 0;
  const remote = answering(async (name) => {
    if (name !== "share.invite") return new Uint8Array();
    await Storage.setItem("calls", String(++calls));
    // The same Node reconnects after the command was sent but before its reply.
    if (calls === 1) attach();
    return toBinary(
      ShareInvitationSchema,
      create(ShareInvitationSchema, { token: Uint8Array.of(calls) }),
    );
  }) as unknown as Remote;
  const attach = () => sharing.attach(remote, "a", create(ReachSchema), "https://a.example");
  attach();
  cleanup(
    sharing.watch((held) => {
      if (calls && !held.pending) void Storage.setItem("settled", "yes");
    }),
  );
  cleanup(() => sharing.attach());
  const client = { sharing } as NativeClient;
  const state = {
    selected: "session",
    nodeId: "a",
    connected: true,
    sessions: [],
    items: [],
  } as unknown as Snapshot;
  return (
    <Window id="share" title="Share">
      <ShareConversation client={client} state={state} onClose={() => {}} />
    </Window>
  );
});
