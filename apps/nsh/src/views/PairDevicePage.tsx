import type { Device, Invite, Pairing } from "@vandra/app";
import {
  AgentAppPage,
  AgentRequest,
  AgentRequestError,
  Button,
  CodeReadout,
  CopyButton,
  FieldError,
  QrCode,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import { scannable } from "../../../web/src/sessions/devices.ts";
import { Critter } from "../brand/Critter.tsx";
import { DoodleBox, InkDots } from "../brand/Doodle.tsx";
import { currentLanguage } from "../language.ts";
import { sharedText, t } from "./messages.ts";
import { pairExpiryTime } from "./pairExpiry.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export type PairingState = {
  operation?: "allow" | "deny";
  pending?: boolean;
  uncertain?: boolean;
  accepted?: boolean;
  error?: string;
};
export function PairDevicePage(props: {
  invite?: Invite;
  now: number;
  error?: string;
  arrivals: readonly Device[];
  pairings: readonly Pairing[];
  pairingStates?: ReadonlyMap<string, PairingState>;
  onBack?: () => void;
  onNewCode?: () => void;
  onAnswerPairing?: (id: string, allow: boolean) => void;
  onCheckPairing?: (id: string) => void;
  onStopPairing?: (id: string) => void;
  onDismissPairing?: (id: string) => void;
}) {
  const chosen = signal("");
  const expired = () => !!props.invite && props.invite.expiresMs <= BigInt(props.now);
  const link = () =>
    props.invite?.links.includes(chosen())
      ? chosen()
      : (scannable(props.invite?.links ?? []) ?? props.invite?.links[0]);
  const host = (value: string) => {
    try {
      return new URL(value).host;
    } catch {
      return sharedText("devices.inviteLink");
    }
  };
  const waiting = () =>
    props.pairings
      .filter((entry) => entry.expiresMs > BigInt(props.now))
      .toSorted((a, b) => Number(a.startedMs - b.startedMs) || a.id.localeCompare(b.id))[0];
  const state = () => (waiting() ? props.pairingStates?.get(waiting()!.id) : undefined);
  const title = () => {
    const pair = waiting();
    if (!pair) return "";
    const key = pair.node
      ? pair.name
        ? "pairing.nodeNamed"
        : "pairing.node"
      : pair.name
        ? "pairing.deviceNamed"
        : "pairing.device";
    return sharedText(key).replace("{name}", pair.name);
  };
  return (
    <AgentAppPage
      testID="pair-device"
      title={sharedText("devices.pair")}
      onBack={props.onBack}
      back={props.onBack ? { label: sharedText("network.title") } : undefined}
    >
      <View class="items-center gap-6 py-6">
        <If
          when={props.error || expired()}
          else={
            <If
              when={props.invite}
              else={
                <DoodleBox width={288} height={288} radius={28} seed={6} draw>
                  <If
                    when={props.onNewCode}
                    else={<InkDots label={sharedText("session.loading")} />}
                  >
                    <Button variant="outline" size="sm" onPress={props.onNewCode}>
                      {sharedText("devices.newCode")}
                    </Button>
                  </If>
                </DoodleBox>
              }
            >
              <If
                when={link()}
                else={
                  <DoodleBox width={288} height={288} radius={28} seed={6} draw>
                    <FieldError>{sharedText("devices.unreachable")}</FieldError>
                  </DoodleBox>
                }
              >
                <DoodleBox width={288} height={288} radius={28} seed={6} draw>
                  <QrCode value={link() ?? ""} size={224} label={sharedText("devices.qr")} />
                </DoodleBox>
                <WorkspaceChoice
                  title={sharedText("devices.address")}
                  value={link() ?? ""}
                  items={(props.invite?.links ?? []).map((value) => ({
                    value,
                    label: host(value),
                  }))}
                  onValueChange={chosen.set}
                />
                <If when={props.invite?.reach}>
                  <CodeReadout
                    value={props.invite?.reach ?? ""}
                    label={sharedText("devices.reach")}
                  />
                </If>
                <Text size="xs" tone="muted">
                  {sharedText("devices.expires").replace(
                    "{when}",
                    pairExpiryTime(
                      Number(props.invite?.expiresMs ?? 0n),
                      props.now,
                      currentLanguage(),
                    ),
                  )}
                </Text>
                <View>
                  <CopyButton
                    value={link() ?? ""}
                    variant="outline"
                    size="sm"
                    showLabel
                    labels={{
                      copy: sharedText("devices.copyLink"),
                      copied: sharedText("devices.copied"),
                      failed: sharedText("devices.copyFailed"),
                    }}
                  />
                </View>
              </If>
            </If>
          }
        >
          <DoodleBox width={288} height={288} radius={28} seed={6} draw>
            <FieldError>{props.error || sharedText("devices.expiredCode")}</FieldError>
          </DoodleBox>
          <If when={props.onNewCode}>
            <Button variant="outline" size="sm" onPress={props.onNewCode}>
              {sharedText("devices.newCode")}
            </Button>
          </If>
        </If>
        <View class="flex-row flex-wrap gap-6 pt-12" role="group">
          <Each of={props.arrivals} key={(device) => device.key}>
            {(device) => (
              <View class="items-center gap-1">
                <Critter id={device().key} mood="happy" size={56} umbrella />
                <Text>{device().name || sharedText("devices.app")}</Text>
              </View>
            )}
          </Each>
        </View>
      </View>
      <If when={waiting()}>
        <AgentRequest
          title={title()}
          description={sharedText("pairing.hint")}
          waiting={state()?.accepted ? { summary: sharedText("request.waiting") } : undefined}
          onAction={({ index }) => waiting() && props.onAnswerPairing?.(waiting()!.id, index === 1)}
          actions={
            props.onAnswerPairing
              ? [
                  {
                    label: sharedText("pairing.deny"),
                    variant: "outline",
                    disabled: !!(state()?.pending || state()?.accepted || state()?.uncertain),
                  },
                  {
                    label: sharedText("pairing.allow"),
                    disabled: !!(state()?.pending || state()?.accepted || state()?.uncertain),
                  },
                ]
              : undefined
          }
        >
          <CodeReadout value={waiting()?.code ?? ""} group={3} label={sharedText("pairing.code")} />
          <If when={state()?.error}>
            <AgentRequestError>{state()?.error}</AgentRequestError>
          </If>
          <If when={state()?.pending && props.onStopPairing}>
            <Button variant="outline" onPress={() => props.onStopPairing?.(waiting()!.id)}>
              Stop waiting
            </Button>
          </If>
          <If when={state()?.uncertain}>
            <View class="flex-row gap-2">
              <If when={props.onCheckPairing}>
                <Button
                  variant="outline"
                  disabled={state()?.pending}
                  onPress={() => props.onCheckPairing?.(waiting()!.id)}
                >
                  {t("devices.checkAgain")}
                </Button>
              </If>
              <If when={state()?.error && props.onDismissPairing}>
                <Button variant="ghost" onPress={() => props.onDismissPairing?.(waiting()!.id)}>
                  {t("devices.dismiss")}
                </Button>
              </If>
            </View>
          </If>
        </AgentRequest>
      </If>
    </AgentAppPage>
  );
}
