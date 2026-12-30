import {
  Alert,
  AlertDescription,
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  Button,
  Input,
  Text,
} from "agentui/native";
import { effect, signal, View } from "nsh";
import { canStop, type DisableGuard } from "./pluginGuards.ts";
import { pt } from "./pluginMessages.ts";
import { sanitizePluginText } from "./pluginText.ts";

export function PluginDisableDialog(props: {
  open: boolean;
  pluginName: string;
  machineName: string;
  permission?: string;
  guard: DisableGuard;
  busy?: boolean;
  onCancel: () => void;
  onConfirm: (phrase: string) => void;
}) {
  const typed = signal("");
  effect(() => {
    if (!props.open) typed.set("");
  });
  const canConfirm = () => !props.busy && canStop(props.guard, typed());

  return (
    <AlertDialog open={props.open} onOpenChange={({ open }) => !open && props.onCancel()}>
      <AlertDialogHeader>
        <AlertDialogTitle
          text={
            props.permission
              ? pt("plugins.confirm.revokeTitle", {
                  name: `${sanitizePluginText(props.pluginName, 80)} · ${sanitizePluginText(props.machineName, 80)}`,
                  permission: sanitizePluginText(props.permission, 80),
                })
              : pt("plugins.confirm.disableTitle", {
                  name: `${sanitizePluginText(props.pluginName, 80)} · ${sanitizePluginText(props.machineName, 80)}`,
                })
          }
        />
        <AlertDialogDescription
          text={
            props.guard.requiredPhrase === "stops agent"
              ? props.guard.activeSessionCount === undefined
                ? pt("plugins.sessionsUnknown")
                : pt("plugins.confirm.agentImpact", { count: props.guard.activeSessionCount })
              : props.guard.lockoutRisk === "sole-method"
                ? pt("plugins.confirm.admissionSole")
                : props.guard.lockoutRisk === "unverified"
                  ? pt("plugins.confirm.admissionUnverified")
                  : props.guard.alternativeMethods.length > 0
                    ? pt("plugins.confirm.admissionAlt", {
                        methods: props.guard.alternativeMethods.join(", "),
                      })
                    : ""
          }
        />
      </AlertDialogHeader>
      <View class="gap-3 py-2">
        <If when={props.guard.activeSessionTitles.length > 0}>
          <View class="gap-1 rounded-md border border-border bg-muted p-2">
            <Each of={props.guard.activeSessionTitles} key={(title) => title}>
              {(title) => (
                <Text size="xs" tone="muted">
                  {title()}
                </Text>
              )}
            </Each>
          </View>
        </If>
        <If
          when={
            props.guard.lockoutRisk === "sole-method" || props.guard.lockoutRisk === "unverified"
          }
        >
          <Alert variant="destructive">
            <AlertDescription>
              {props.guard.lockoutRisk === "sole-method"
                ? pt("plugins.confirm.admissionSole")
                : pt("plugins.confirm.admissionUnverified")}
            </AlertDescription>
          </Alert>
        </If>
        <If when={props.guard.requiredPhrase !== ""}>
          <View class="gap-1">
            <Text size="xs" tone="muted">
              {pt("plugins.confirm.typePhrase", { phrase: props.guard.requiredPhrase })}
            </Text>
            <Input
              testID="plugin-confirm-phrase"
              accessibilityLabel={props.guard.requiredPhrase}
              value={typed()}
              placeholder={props.guard.requiredPhrase}
              disabled={props.busy}
              onValueChange={(event) => typed.set(event.value)}
            />
          </View>
        </If>
      </View>
      <AlertDialogFooter>
        <Button variant="outline" disabled={props.busy} onPress={props.onCancel}>
          {pt("plugins.cancel")}
        </Button>
        <Button
          testID="plugin-confirm-submit"
          variant="destructive"
          disabled={!canConfirm()}
          onPress={() => props.onConfirm(typed().trim())}
        >
          {pt("plugins.confirm.confirm")}
        </Button>
      </AlertDialogFooter>
    </AlertDialog>
  );
}
