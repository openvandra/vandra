import { OptionKind, type Request } from "@vandra/app";
import {
  AgentRequest,
  AgentRequestError,
  AgentRequestTitle,
  Button,
  Markdown,
  Text,
  ToolCallData,
} from "agentui/native";
import { platform, View } from "nsh";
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
  const touch = platform.idiom === "phone" || platform.idiom === "pad";
  const title = () =>
    permission()
      ? sharedText("request.permission").replace("{tool}", permission()!.tool)
      : t("request.title");
  const shortcutFor = (index: number) => {
    const all = options();
    const option = all[index];
    if (!option) return undefined;
    if (all.findIndex((candidate) => candidate.kind === option.kind) !== index) return undefined;
    if (option.kind === OptionKind.REJECT) return "Esc";
    if (option.kind === OptionKind.ALLOW_ONCE) return "↵";
    return undefined;
  };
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
      footer={
        options().length > 0 ? (
          <View class="w-full gap-1.5">
            <Each of={options()} key={(option) => option.id}>
              {(option, index) => {
                const shortcut = () => shortcutFor(index());
                return (
                  <Button
                    testID={`answer-${option().id}`}
                    accessibilityLabel={option().label}
                    size="sm"
                    variant={index() === 0 ? "default" : "outline"}
                    disabled={disabled()}
                    class={
                      touch
                        ? "w-full h-auto min-h-11 py-2 px-3 justify-between items-center whitespace-normal"
                        : "w-full h-auto min-h-8 py-1.5 px-3 justify-between items-center whitespace-normal"
                    }
                    onPress={() => {
                      if (!disabled()) props.onAnswer(option().id);
                    }}
                  >
                    <Text
                      tone="inherit"
                      size={touch ? "md" : "2sm"}
                      class="flex-1 min-w-0 whitespace-normal text-left"
                    >
                      {option().label}
                    </Text>
                    <If when={!touch && shortcut()}>
                      <Text tone="inherit" size="xs" class="shrink-0 opacity-60 font-medium">
                        {shortcut()}
                      </Text>
                    </If>
                  </Button>
                );
              }}
            </Each>
          </View>
        ) : undefined
      }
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
