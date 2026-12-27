import { StatusMark } from "agentui/native";
import { View } from "nsh";
import { t } from "./messages.ts";

export function CatchingUp() {
  return (
    <View class="size-8 items-center justify-center">
      <StatusMark tone="neutral" busy grey label={t("session.catchingUp")} />
    </View>
  );
}
