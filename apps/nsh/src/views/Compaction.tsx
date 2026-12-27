import { MessageDivider, MessageDividerAction } from "agentui/native";
import { signal, View } from "nsh";
import { AnswerMarkdown } from "./AnswerMarkdown.tsx";
import { t } from "./messages.ts";

export function Compaction(props: { summary: string; running: boolean }) {
  const open = signal(false);
  return (
    <View class="gap-2">
      <MessageDivider running={props.running}>
        {t(props.running ? "compaction.running" : "compaction.done")}
        {props.summary ? (
          <MessageDividerAction onPress={() => open.set(!open())}>
            {t(open() ? "compaction.hide" : "compaction.show")}
          </MessageDividerAction>
        ) : undefined}
      </MessageDivider>
      <If when={open()}>
        <AnswerMarkdown compact streaming={props.running} text={props.summary} />
      </If>
    </View>
  );
}
