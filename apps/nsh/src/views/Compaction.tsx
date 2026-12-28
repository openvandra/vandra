import { ActivityDivider, MessageDividerAction } from "agentui/native";
import { signal, View } from "nsh";
import { AnswerMarkdown } from "./AnswerMarkdown.tsx";
import { t } from "./messages.ts";
import { pendingRef } from "./replyRefs.ts";

export function Compaction(props: {
  summary: string;
  running: boolean;
  paused?: boolean;
  startedAt?: number;
}) {
  const open = signal(false);
  const text = () => {
    const s = props.summary;
    return props.running ? s.slice(0, s.length - pendingRef(s).length) : s;
  };
  return (
    <View class="gap-2">
      <ActivityDivider
        label={t(props.running ? "compaction.running" : "compaction.done")}
        running={props.running}
        paused={!!props.paused}
        startedAt={props.startedAt}
      >
        {props.summary ? (
          <MessageDividerAction onPress={() => open.set(!open())}>
            {t(open() ? "compaction.hide" : "compaction.show")}
          </MessageDividerAction>
        ) : undefined}
      </ActivityDivider>
      <If when={open()}>
        <AnswerMarkdown compact streaming={props.running} text={text()} />
      </If>
    </View>
  );
}
