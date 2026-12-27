import { create } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import { RequestSchema } from "@vandra/app";
import { mount, Storage, Text, View } from "nsh";
import { Button } from "nsh/base";
import { NativeClient } from "./src/client/client.ts";
import { PermissionRequest } from "./src/PermissionRequest.tsx";

// The outcome of a sent secret is lost, and the Node is read anew.
class ProbeClient extends NativeClient {
  sent = 0;
  read: (() => void) | undefined;
  override async answerSecret(_id: string, values: Readonly<Record<string, string>> | null) {
    await Storage.setItem("sent", JSON.stringify(values));
    if (this.sent++ === 0) throw new Uncertain(new Uint8Array(16), "Synthetic lost outcome");
  }
  override stillAsked(_id: string, fn: () => void) {
    this.read = fn;
    void Storage.setItem("reading", "true");
    return () => {
      this.read = undefined;
    };
  }
}

mount(() => {
  const client = new ProbeClient();
  const request = create(RequestSchema, {
    id: "synthetic",
    kind: {
      case: "secret",
      value: { label: "Synthetic token", fields: [{ name: "token", label: "Token" }] },
    },
  });
  return (
    <View class="flex-1">
      <PermissionRequest client={client} request={request} connected snapshot={client.snapshot} />
      <Button testID="read" onPress={() => client.read?.()}>
        <Text>Read</Text>
      </Button>
    </View>
  );
});
