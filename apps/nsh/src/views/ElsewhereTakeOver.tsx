import type { Elsewhere } from "@vandra/app";
import { AgentRequest, AgentRequestError, Button } from "agentui/native";
import { sharedText, t } from "./messages.ts";

export function ElsewhereTakeOver(props: {
  elsewhere: Elsewhere;
  phase?: "pending" | "accepted" | "uncertain" | "rejected";
  error?: string;
  onTakeOver?: () => void;
  onCheck?: () => void;
}) {
  const title = () =>
    sharedText(
      props.elsewhere.terminal
        ? props.elsewhere.busy
          ? "elsewhere.terminalBusy"
          : "elsewhere.terminalIdle"
        : props.elsewhere.busy
          ? "elsewhere.appBusy"
          : "elsewhere.appIdle",
    );
  const blocked = () =>
    props.phase === "pending" || props.phase === "accepted" || props.phase === "uncertain";
  return (
    <AgentRequest
      collapsible={false}
      title={title()}
      onAction={() => props.onTakeOver?.()}
      actions={
        props.onTakeOver
          ? [
              {
                label: sharedText("elsewhere.takeOver"),
                disabled: blocked(),
              },
            ]
          : undefined
      }
    >
      <If when={props.error}>
        <AgentRequestError>{props.error}</AgentRequestError>
      </If>
      <If when={props.phase === "uncertain" && props.onCheck}>
        <Button variant="outline" onPress={() => props.onCheck?.()}>
          {t("devices.checkAgain")}
        </Button>
      </If>
    </AgentRequest>
  );
}
