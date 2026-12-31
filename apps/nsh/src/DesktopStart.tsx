import { Button, Text } from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { ManagedNode } from "vandra-keychain";
import { managedNode } from "./managed-node.ts";
import { NetworkShell } from "./NetworkShell.tsx";
import { sweepShares } from "./share-file.ts";

export function DesktopStart(props: { claim?: () => Promise<boolean> }) {
  const ready = signal(false);
  const checking = signal(false);
  const message = signal("");
  let resumeLocal = false;
  let closed = false;
  cleanup(() => {
    closed = true;
  });
  const attempt = async () => {
    if (closed || checking() || ready()) return;
    checking.set(true);
    try {
      const acquired = await (props.claim ? props.claim() : ManagedNode.claim());
      if (closed) return;
      if (acquired) {
        if (!props.claim) resumeLocal = await ManagedNode.resumeLocal();
        if (!closed) ready.set(true);
      } else
        message.set(
          "Vandra is already running. Quit it with ⌘Q, then try again. Closing its window is not enough.",
        );
    } catch {
      if (!closed)
        message.set("Vandra could not open its data directory. Check access and try again.");
    } finally {
      if (!closed) checking.set(false);
    }
  };
  void attempt();
  return (
    <If
      when={ready()}
      else={
        <View class="flex-1 items-center justify-center gap-4 bg-background p-6 text-foreground">
          <If when={!!message()}>
            <Text>{message()}</Text>
            <Button testID="retry-open" disabled={checking()} onPress={() => void attempt()}>
              Try again
            </Button>
          </If>
        </View>
      }
    >
      <DesktopWorkspace resumeLocal={resumeLocal} />
    </If>
  );
}

// Do not construct the manager or open a saved Network before the claim.
function DesktopWorkspace(props: { resumeLocal: boolean }) {
  void sweepShares();
  const network = managedNode(undefined, ManagedNode, { resumeLocal: props.resumeLocal });
  return <NetworkShell network={network} />;
}
