import type { Guest } from "@vandra/app";
import { Badge, Chip } from "agentui/native";
import { View } from "nsh";
import { sharedText } from "./messages.ts";
import { shareHex } from "./sharing.ts";

export function GuestAttribution(props: { guest?: Guest }) {
  return (
    <If when={props.guest}>
      <View class="flex-row items-center gap-1">
        <Chip>
          {props.guest?.name ||
            shareHex(props.guest?.network ?? new Uint8Array()).slice(0, 12) ||
            sharedText("share.guest")}
        </Chip>
        <If when={props.guest?.anonymous}>
          <Badge variant="outline">{sharedText("guest.anonymous")}</Badge>
        </If>
      </View>
    </If>
  );
}
