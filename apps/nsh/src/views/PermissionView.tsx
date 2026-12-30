import { OptionKind, type Request } from "@vandra/app";
import {
  AgentRequest,
  AgentRequestError,
  AgentRequestTitle,
  Markdown,
  Text,
  ToolCallData,
} from "agentui/native";
import { View } from "nsh";
import { replyDocument } from "./AnswerMarkdown.tsx";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { sharedText, t } from "./messages.ts";
import { permissionOptions } from "./permissionDisplay.ts";

export function PermissionView(props: {
  request: Request;
  connected: boolean;
  pending: boolean;
  accepted: boolean;
  uncertain: boolean;
  error: string;
  onAnswer: (option: string) => void;
}) {
  const permission = () =>
    props.request.kind.case === "permission" ? props.request.kind.value : undefined;
  const options = () => (permission() ? permissionOptions(permission()!) : []);
  const disabled = () =>
    !props.connected ||
    props.pending ||
    props.accepted ||
    props.uncertain ||
    !!props.request.answer;
  const title = () =>
    permission()
      ? sharedText("request.permission").replace("{tool}", permission()!.tool)
      : t("request.title");
  return (
    <AgentRequest
      testID="permission-request"
      title={title()}
      description={permission()?.title}
      icon="Shield01"
      header={
        props.request.guest ? (
          <View class="flex-row items-center gap-2">
            <AgentRequestTitle>{title()}</AgentRequestTitle>
            <GuestAttribution guest={props.request.guest} />
          </View>
        ) : undefined
      }
      decision={props.request.answer ? { summary: t("request.recorded") } : undefined}
      waiting={props.accepted ? { summary: t("request.waiting") } : undefined}
      actions={options().map((option, index, all) => ({
        label: option.label,
        shortcut:
          all.findIndex((candidate) => candidate.kind === option.kind) === index
            ? option.kind === OptionKind.REJECT
              ? "Esc"
              : option.kind === OptionKind.ALLOW_ONCE
                ? "↵"
                : undefined
            : undefined,
        testID: `answer-${option.id}`,
        variant: index === all.length - 1 ? ("default" as const) : ("ghost" as const),
        disabled: disabled(),
      }))}
      onAction={({ index }) => {
        if (disabled()) return;
        const option = options()[index];
        if (option) props.onAnswer(option.id);
      }}
    >
      <If when={permission()} else={<Text tone="muted">{t("request.unsupported")}</Text>}>
        <View class="gap-2">
          <Markdown
            document={replyDocument(permission()?.detail ?? "")}
            links="report"
            chipsOnly
            linkProtocols={["vandra"]}
            chipUrls={[]}
          >
            {permission()?.detail ?? ""}
          </Markdown>
          <If
            when={permission()?.inputTruncated}
            else={
              <If when={permission()?.input}>
                <ToolCallData
                  value={permission()?.input ?? ""}
                  language="json"
                  title={sharedText("tool.input")}
                  labels={{
                    raw: sharedText("tool.raw"),
                    copy: sharedText("code.copy"),
                    copied: sharedText("turn.copied"),
                    failed: sharedText("copy.failed"),
                    empty: sharedText("tool.empty"),
                  }}
                />
              </If>
            }
          >
            <Text tone="muted">{sharedText("request.truncated")}</Text>
          </If>
        </View>
      </If>
      <If when={props.error}>
        <AgentRequestError>{props.error}</AgentRequestError>
      </If>
    </AgentRequest>
  );
}
