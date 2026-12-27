import { validName } from "@openvandra/keywire";
import { type Grant, ShareLevel } from "@vandra/app";
import { AgentAppPage, Button, Field, FieldError, FieldLabel, Input, Text } from "agentui/native";
import { signal, View } from "nsh";
import { sharedText, t } from "./messages.ts";

export function GuestInvite(props: {
  grant?: Grant;
  anonymous?: boolean;
  initialName?: string;
  pending?: boolean;
  phase?: "pending" | "accepted" | "uncertain" | "rejected";
  error?: string;
  onCheck?: () => void;
  onOpen?: (name?: string) => void;
}) {
  const name = signal(props.initialName ?? "");
  const blocked = () =>
    props.pending ||
    props.phase === "pending" ||
    props.phase === "accepted" ||
    props.phase === "uncertain";
  const level = () =>
    props.grant?.level === ShareLevel.MESSAGE
      ? "guest.message"
      : props.grant?.level === ShareLevel.APPROVE
        ? "guest.approve"
        : props.grant?.level === ShareLevel.MANAGE
          ? "guest.manage"
          : "guest.view";
  return (
    <AgentAppPage
      title={props.grant?.title || sharedText("guest.open")}
      description={
        props.grant ? sharedText("guest.shares").replace("{name}", props.grant.sharer) : undefined
      }
    >
      <If when={props.grant} else={<Text tone="destructive">{sharedText("guest.refused")}</Text>}>
        <View class="gap-4">
          <Text tone="muted">
            {sharedText(level())} ·{" "}
            {props.grant?.expiresMs
              ? sharedText("guest.until").replace(
                  "{date}",
                  new Date(Number(props.grant.expiresMs)).toLocaleDateString(),
                )
              : sharedText("guest.never")}{" "}
            ·{" "}
            {sharedText(
              props.grant?.scope?.kind.case === "from"
                ? "guest.from"
                : props.grant?.scope?.kind.case === "snapshot"
                  ? "guest.snapshot"
                  : "guest.whole",
            )}
          </Text>
          <If when={props.anonymous}>
            <Field>
              <FieldLabel text={sharedText("guest.name")} />
              <Input
                value={name()}
                disabled={blocked()}
                onValueChange={(event) => name.set(event.value.slice(0, 4097))}
              />
            </Field>
          </If>
          <If when={props.error}>
            <FieldError>{props.error ?? ""}</FieldError>
          </If>
          <If when={props.phase === "uncertain" && props.onCheck}>
            <Button variant="outline" onPress={() => props.onCheck?.()}>
              {t("devices.checkAgain")}
            </Button>
          </If>
          <Button
            disabled={
              !props.onOpen ||
              blocked() ||
              (props.anonymous && (name().length > 4096 || !validName(name())))
            }
            onPress={() => props.onOpen?.(props.anonymous ? name() : undefined)}
          >
            {sharedText(
              props.pending || props.phase === "pending" || props.phase === "accepted"
                ? "guest.opening"
                : "guest.open",
            )}
          </Button>
        </View>
      </If>
    </AgentAppPage>
  );
}
