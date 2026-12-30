import { Alert, AlertDescription, Button } from "agentui/native";
import { View } from "nsh";
import { canReviewOperation, type PluginOpRecord } from "../client/plugins.ts";
import { pt } from "./pluginMessages.ts";
import { sanitizePluginText } from "./pluginText.ts";

export function PluginOperation(props: {
  op?: PluginOpRecord;
  onStop?: () => void;
  onCheck?: () => void;
  onDismiss?: () => void;
  onRead?: () => void;
  onReviewed?: () => void;
}) {
  const phase = () => props.op?.phase;
  const uncertain = () => phase() === "uncertain";
  const message = () => {
    const op = props.op;
    switch (op?.phase) {
      case "checking":
        return pt("plugins.uncertain.checking");
      case "verifying":
        return pt("plugins.verifying");
      case "changed":
        return pt("plugins.stateChanged");
      case "read-failed":
        return pt("plugins.verifyFailed");
      case "rejected":
        return op.notFound ? pt("plugins.notFound") : sanitizePluginText(op.error);
      case "uncertain": {
        if (op.hidden) return "";
        const body = op.checkStatus
          ? pt(`plugins.uncertain.${op.checkStatus}`)
          : pt("plugins.uncertain.body");
        return `${pt("plugins.uncertain.title")} — ${body}`;
      }
      default:
        return "";
    }
  };
  return (
    <>
      <If when={message()}>
        <Alert variant={phase() === "rejected" ? "destructive" : "warning"}>
          <AlertDescription>{message()}</AlertDescription>
        </Alert>
      </If>
      <If when={phase() === "pending" && props.onStop}>
        <Button
          testID={`plugin-stop:${props.op?.action}`}
          variant="outline"
          size="sm"
          class="self-start"
          onPress={props.onStop}
        >
          {pt("plugins.stopWaiting")}
        </Button>
      </If>
      <If when={phase() === "read-failed" && props.onRead}>
        <Button
          testID={`plugin-reread:${props.op?.action}`}
          variant="outline"
          size="sm"
          class="self-start"
          onPress={props.onRead}
        >
          {pt("plugins.reread")}
        </Button>
      </If>
      <If when={uncertain()}>
        <View class="flex-row flex-wrap gap-2">
          <Button
            testID={
              props.op?.action === "configure"
                ? "plugin-check-outcome"
                : `plugin-check:${props.op?.action}`
            }
            variant="outline"
            onPress={props.onCheck}
          >
            {pt("plugins.checkOutcome")}
          </Button>
          <If when={!props.op?.hidden}>
            <Button testID="plugin-dismiss-op" variant="ghost" onPress={props.onDismiss}>
              {pt("plugins.dismiss")}
            </Button>
          </If>
        </View>
      </If>
      <If when={props.onReviewed && canReviewOperation(props.op)}>
        <Button
          testID="plugin-reviewed"
          class="self-start"
          variant="outline"
          onPress={props.onReviewed}
        >
          {pt("plugins.uncertain.reviewed")}
        </Button>
      </If>
    </>
  );
}
