import {
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  Button,
} from "agentui/native";
import { signal, View } from "nsh";

export function ForgetPairing(props: {
  testID: string;
  disabled?: boolean;
  pending?: boolean;
  version: number | undefined;
  onForget: (version: number) => void;
}) {
  const asking = signal<number | undefined>(undefined);
  const open = () => asking() !== undefined && asking() === props.version;
  return (
    <>
      <Button
        testID={props.testID}
        variant="ghost"
        disabled={props.disabled || props.version === undefined}
        onPress={() => asking.set(props.version)}
      >
        Forget pairing
      </Button>
      <AlertDialog
        open={open()}
        onOpenChange={(event) => {
          if (!event.open) asking.set(undefined);
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle text="Forget this pairing?" />
          <AlertDialogDescription
            text={
              props.pending
                ? "If the Node already approved this device, revoke it on the Node first. Forgetting removes the saved identity here only. You will need to pair again."
                : "This device will be disconnected immediately and must pair again to reconnect. Messages waiting to be sent are deleted."
            }
          />
        </AlertDialogHeader>
        <AlertDialogFooter>
          <View class="flex-row gap-2">
            <Button variant="outline" onPress={() => asking.set(undefined)}>
              Cancel
            </Button>
            <Button
              testID={`${props.testID}-confirm`}
              variant="destructive"
              disabled={props.disabled || props.version === undefined}
              onPress={() => {
                const asked = asking();
                if (props.disabled || asked === undefined || asked !== props.version) return;
                asking.set(undefined);
                props.onForget(asked);
              }}
            >
              Forget
            </Button>
          </View>
        </AlertDialogFooter>
      </AlertDialog>
    </>
  );
}
