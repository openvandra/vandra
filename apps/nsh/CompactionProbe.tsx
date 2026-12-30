import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { ItemSchema, SessionSchema, SessionState } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { languagePreference } from "./src/language.ts";
import { SessionView } from "./src/views/SessionView.tsx";

mount(() => {
  languagePreference.set("en");
  const start = Date.now() - 98000;
  const state = signal("active");
  const visible = signal(true);
  const connected = signal(true);
  const item = () => {
    const id = state() === "unknown" ? "legacy" : "compact";
    if (state() === "cancel" || state() === "fail")
      return create(ItemSchema, {
        id,
        kind: { case: "notice", value: { error: state() === "fail", text: state() } },
      });
    return create(ItemSchema, {
      id,
      atMs: state() === "unknown" || state() === "empty" ? 0n : BigInt(start),
      kind: { case: "compaction", value: { summary: state() === "done" ? "Field notes" : "" } },
    });
  };
  return (
    <Window id="summary" title="Field guide">
      <View class="flex-1 bg-background text-foreground">
        <View class="flex-row">
          <Button testID="connect" onPress={() => connected.set(!connected())}>
            Connect
          </Button>
          <Button testID="switch" onPress={() => visible.set(!visible())}>
            Switch
          </Button>
          <Button testID="done" onPress={() => state.set("done")}>
            Done
          </Button>
        </View>
        <View class="flex-row">
          <Button testID="cancel" onPress={() => state.set("cancel")}>
            Cancel
          </Button>
          <Button testID="fail" onPress={() => state.set("fail")}>
            Fail
          </Button>
          <Button testID="unknown" onPress={() => state.set("unknown")}>
            Unknown
          </Button>
        </View>
        <View class="flex-row">
          <Button testID="empty" onPress={() => state.set("empty")}>
            Empty
          </Button>
          <Button testID="same" onPress={() => state.set("same")}>
            Same
          </Button>
          <Button testID="stopping" onPress={() => state.set("stopping")}>
            Stopping
          </Button>
        </View>
        <If when={visible()}>
          <SessionView
            session={
              state() === "stopping"
                ? create(SessionSchema, { state: SessionState.CANCELLING })
                : undefined
            }
            items={[item()]}
            liveIds={state() === "done" ? [] : [item().id]}
            requests={[]}
            running={state() !== "done"}
            runningSince={state() === "same" ? start : start - 70000}
            connected={connected()}
            moreHistory={false}
            loadingHistory={false}
            historyLimited={false}
            onLoadEarlier={() => {}}
          />
        </If>
      </View>
    </Window>
  );
});
