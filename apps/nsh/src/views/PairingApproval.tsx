import type { NodeRow, Pairing } from "@vandra/app";
import {
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  Button,
  CodeReadout,
  FieldError,
  Text,
} from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import { Critter } from "../brand/Critter.tsx";
import { DoodleBox } from "../brand/Doodle.tsx";
import type { TrackedCommand } from "../client/device-commands.ts";
import { sharedText, t } from "./messages.ts";
import { expiryDelayMs, nextLivePairing, pairingHeading } from "./pairingApproval.ts";

export function PairingApproval(props: {
  pairings: readonly NodeRow<Pairing>[];
  commands?: ReadonlyMap<string, TrackedCommand<"allow" | "deny">>;
  multi?: boolean;
  onAnswer: (nodeId: string, id: string, allow: boolean) => Promise<void>;
  onStop?: (nodeId: string, id: string) => void;
  onCheck?: (nodeId: string, id: string) => Promise<void>;
  onDismiss?: (nodeId: string, id: string) => void;
}) {
  const now = signal(Date.now());
  const localError = signal("");
  const waiting = () => nextLivePairing(props.pairings, now());
  let lastId = "";
  let timer: ReturnType<typeof setTimeout> | undefined;
  const clearTimer = () => {
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
  };
  effect(() => {
    clearTimer();
    const entry = waiting();
    const nextId = entry?.id ?? "";
    if (nextId !== lastId) {
      lastId = nextId;
      localError.set("");
    }
    if (!entry) return;
    const delay = expiryDelayMs(entry.row.expiresMs, now());
    if (delay !== undefined) {
      timer = setTimeout(() => now.set(Date.now()), delay);
    }
  });
  cleanup(clearTimer);

  const command = () => {
    const entry = waiting();
    return entry ? props.commands?.get(entry.id) : undefined;
  };
  const pending = () => command()?.phase === "pending";
  const accepted = () => command()?.phase === "accepted";
  const uncertain = () => command()?.phase === "uncertain";
  const disabled = () => pending() || accepted() || uncertain();
  const errorMessage = () => localError() || command()?.error || "";
  const title = () => {
    const entry = waiting();
    if (!entry) return "";
    return pairingHeading(entry.row, props.multi ? entry.node.name : undefined);
  };
  const answer = (allow: boolean) => {
    const entry = waiting();
    if (!entry || disabled()) return;
    localError.set("");
    void props.onAnswer(entry.node.key, entry.row.id, allow).catch((cause) => {
      if (waiting()?.id === entry.id) localError.set(String(cause));
    });
  };
  const check = () => {
    const entry = waiting();
    if (!entry || !props.onCheck || pending()) return;
    localError.set("");
    void props.onCheck(entry.node.key, entry.row.id).catch((cause) => {
      if (waiting()?.id === entry.id) localError.set(String(cause));
    });
  };

  return (
    <If when={waiting()}>
      <AlertDialog open>
        <View class="items-center gap-4 pt-2" testID="pairing-approval-dialog">
          <Critter id={waiting()?.row.id ?? ""} mood="looking" size={72} />
          <AlertDialogHeader>
            <AlertDialogTitle text={title()} />
            <AlertDialogDescription text={sharedText("pairing.hint")} />
          </AlertDialogHeader>
          <DoodleBox width={240} height={80} seed={9} draw>
            <CodeReadout
              value={waiting()?.row.code ?? ""}
              group={3}
              label={sharedText("pairing.code")}
            />
          </DoodleBox>
          <If when={accepted()}>
            <Text size="xs" tone="muted">
              {sharedText("request.waiting")}
            </Text>
          </If>
          <If when={errorMessage()}>
            <FieldError>{errorMessage()}</FieldError>
          </If>
          <If when={pending() && !!props.onStop}>
            <Button
              variant="outline"
              size="sm"
              onPress={() => {
                const entry = waiting();
                if (entry) props.onStop?.(entry.node.key, entry.row.id);
              }}
            >
              Stop waiting
            </Button>
          </If>
          <If when={uncertain()}>
            <View class="flex-row gap-2">
              <If when={!!props.onCheck}>
                <Button variant="outline" size="sm" disabled={pending()} onPress={check}>
                  {t("devices.checkAgain")}
                </Button>
              </If>
              <If when={!!errorMessage() && !!props.onDismiss}>
                <Button
                  variant="ghost"
                  size="sm"
                  onPress={() => {
                    const entry = waiting();
                    if (entry) props.onDismiss?.(entry.node.key, entry.row.id);
                    localError.set("");
                  }}
                >
                  {t("devices.dismiss")}
                </Button>
              </If>
            </View>
          </If>
        </View>
        <AlertDialogFooter>
          <View class="flex-row gap-2">
            <Button
              testID="pairing-approval-deny"
              variant="outline"
              disabled={disabled()}
              onPress={() => answer(false)}
            >
              {sharedText("pairing.deny")}
            </Button>
            <Button
              testID="pairing-approval-allow"
              disabled={disabled()}
              onPress={() => answer(true)}
            >
              {sharedText("pairing.allow")}
            </Button>
          </View>
        </AlertDialogFooter>
      </AlertDialog>
    </If>
  );
}
