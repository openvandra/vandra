import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { SessionSchema } from "@vandra/app";
import { cleanup, mount, Storage } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { readNativeLink } from "./src/client/native-links.ts";
import { NativeApp } from "./src/NativeApp.tsx";

class ProbeClient extends NativeClient {
  override open(id: string) {
    if (id) void Storage.setItem("opened-session", id);
  }
}
mount(() => {
  const client = new ProbeClient();
  const link = readNativeLink(
    "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4",
  );
  if (link.kind !== "session") throw new Error("Expected synthetic session");
  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    sessionsReady: true,
    networkId: link.target.network,
    nodeResourceId: link.target.node,
    sessions: [create(SessionSchema, { id: link.target.session })],
  });
  cleanup(() => void client.close());
  return <NativeApp client={client} />;
});
