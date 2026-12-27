import { Uncertain } from "@openvandra/keywire/state";
import { Button, FieldError, Text } from "agentui/native";
import { signal, View } from "nsh";
import type { WriteRecovery } from "../client/write-recovery.ts";
import { currentLanguage } from "../language.ts";
import { actionLabel } from "./StopWaiting.tsx";

const messages = {
  unchecked: [
    "The Node hasn’t confirmed this action. Check its status before trying again.",
    "节点尚未确认上次操作，请先查询结果。",
  ],
  checking: ["Checking the previous action…", "正在查询上次操作…"],
  pending: [
    "The Node is still processing this action. No new request was sent.",
    "节点仍在处理上次操作，未发送新请求。",
  ],
  failed: [
    "Couldn’t check the outcome. Check again when the connection is stable.",
    "未能查到结果，请在连接稳定后重新查询。",
  ],
  missing: [
    "The Node has no record of this action. It may already have taken effect.",
    "节点没有这次操作的记录，但操作可能已生效。",
  ],
  "no-id": [
    "There’s no command ID to check. The action may already have taken effect.",
    "上次操作没有命令编号，无法查询，但操作可能已生效。",
  ],
} as const;

export function WriteRecoveryPanel(props: {
  actions?: readonly WriteRecovery[];
  connected: boolean;
  onSuccess?: (action: string, value: unknown) => void;
  onAbandon?: (action: string) => void;
}) {
  const error = signal("");
  const zh = () => currentLanguage() === "zh-Hans";
  const ready = (item: WriteRecovery) => item.status === "missing" || item.status === "no-id";
  const run = async (item: WriteRecovery, retry: boolean) => {
    if (!props.connected) return;
    error.set("");
    const success = props.onSuccess;
    try {
      const result = await (retry ? item.retry() : item.check());
      if (retry || result) success?.(item.action, result);
    } catch (cause) {
      // A still-held command has a more specific explanation below.
      if (
        !(cause instanceof Uncertain) &&
        !props.actions?.some((entry) => entry.action === item.action)
      )
        error.set(cause instanceof Error ? cause.message : String(cause));
    }
  };
  return (
    <>
      <Each of={props.connected ? (props.actions ?? []) : []} key={(entry) => entry.action}>
        {(item) => (
          <View class="gap-2 rounded-lg border border-border bg-muted p-3">
            <Text size="sm" weight="medium">
              {`${zh() ? "上次操作" : "Previous action"} · ${actionLabel(item().action)}`}
            </Text>
            <Text size="sm">{messages[item().status][zh() ? 1 : 0]}</Text>
            <If when={item().action.startsWith("create:")}>
              <Text size="sm">
                {zh()
                  ? "上一条分享可能已经建好，请先看分享列表。重试将沿用上次的权限和范围。"
                  : "The previous share may already exist. Check your shares first. Retrying uses the original permissions and scope."}
              </Text>
            </If>
            <If when={item().action === "lending:offer"}>
              <Text size="sm">
                {zh()
                  ? "请先查看出借邀请列表，以免重复发放。"
                  : "Check your invitations first to avoid issuing a second one."}
              </Text>
            </If>
            <If
              when={ready(item())}
              else={
                <View class="flex-row">
                  <Button
                    testID="write-check"
                    variant="outline"
                    disabled={item().status === "checking"}
                    onPress={() => void run(item(), false)}
                  >
                    {zh() ? "查询结果" : "Check again"}
                  </Button>
                </View>
              }
            >
              <View class="flex-row flex-wrap gap-2">
                <Button testID="write-retry" onPress={() => void run(item(), true)}>
                  {zh() ? "再试一次" : "Try again"}
                </Button>
                <Button
                  testID="write-abandon"
                  variant="outline"
                  onPress={() => {
                    const entry = item();
                    if (props.connected && entry.abandon()) {
                      error.set("");
                      props.onAbandon?.(entry.action);
                    }
                  }}
                >
                  {zh() ? "放弃上次操作" : "Give up previous action"}
                </Button>
              </View>
            </If>
          </View>
        )}
      </Each>
      <If when={error()}>
        <FieldError>{error()}</FieldError>
      </If>
    </>
  );
}
