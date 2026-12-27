import { type CloudflareConnect, CloudflareStage, type Relays } from "@vandra/app";
import {
  AgentAppPage,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  Input,
  Text,
} from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import {
  type CloudflarePlace,
  connectStep,
  deploySteps,
  placeIn,
  WORKERS_DEV,
} from "../../../web/src/sessions/cloudflare.ts";
import { sharedText, t } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function validCloudflareToken(value: string) {
  return value.length <= 4096 && !!value.trim();
}

export function CloudflareConnectPage(props: {
  relays?: Relays;
  answer?: CloudflareConnect;
  pending?: boolean;
  uncertain?: boolean;
  error?: string;
  onConnect?: (
    token: string,
    account?: string,
    place?: CloudflarePlace,
  ) => Promise<CloudflareConnect | undefined>;
  onCheck?: () => void;
  onOpenUrl?: (url: string) => void;
  onClose: () => void;
}) {
  const token = signal("");
  const account = signal("");
  const zone = signal("");
  const name = signal("vandra-relay");
  const answer = signal<CloudflareConnect | undefined>(props.answer);
  effect(() => answer.set(props.answer));
  const busy = signal(false);
  const error = signal("");
  let disposed = false;
  cleanup(() => {
    disposed = true;
    token.set("");
  });
  const step = () => connectStep(answer(), props.relays);
  const blocked = () => busy() || props.pending || props.uncertain;
  const selectedZone = () => {
    const s = step();
    return s.kind === "place"
      ? s.zones.find((entry) => entry.id === (zone() || s.zones[0]?.id || ""))
      : undefined;
  };
  const place = () => (selectedZone() ? placeIn(name(), selectedZone()!) : WORKERS_DEV);
  const submit = async () => {
    const current = step();
    if (
      !props.onConnect ||
      blocked() ||
      !validCloudflareToken(token()) ||
      (current.kind === "account" && !account()) ||
      (current.kind === "place" && !place())
    )
      return;
    if (
      current.kind !== "token" &&
      current.kind !== "failed" &&
      current.kind !== "account" &&
      current.kind !== "place"
    )
      return;
    busy.set(true);
    error.set("");
    try {
      const result = await props.onConnect(
        token().trim(),
        current.kind === "account"
          ? account()
          : current.kind === "place"
            ? current.account
            : undefined,
        current.kind === "place" ? place() : undefined,
      );
      if (!disposed && result) answer.set(result);
    } catch (cause) {
      if (!disposed) error.set(cause instanceof Error ? cause.message : String(cause));
    } finally {
      if (!disposed) busy.set(false);
    }
  };
  return (
    <AgentAppPage title={sharedText("cloudflare.connect")}>
      <View class="gap-4">
        <If when={step().kind === "token" || step().kind === "failed"}>
          <Text>{sharedText("cloudflare.step.account")}</Text>
          <If when={props.onOpenUrl}>
            <Button
              variant="outline"
              onPress={() => props.onOpenUrl?.("https://dash.cloudflare.com/")}
            >
              {sharedText("cloudflare.openCloudflare")}
            </Button>
          </If>
          <Text>{sharedText("cloudflare.step.token")}</Text>
          <If when={props.onOpenUrl && props.relays?.cloudflare?.tokenUrl}>
            <Button
              variant="outline"
              onPress={() => props.onOpenUrl?.(props.relays?.cloudflare?.tokenUrl ?? "")}
            >
              {sharedText("cloudflare.createToken")}
            </Button>
          </If>
        </If>
        <If
          when={
            step().kind === "token" ||
            step().kind === "failed" ||
            step().kind === "account" ||
            step().kind === "place"
          }
        >
          <Field>
            <FieldLabel text={sharedText("cloudflare.step.paste")} />
            <Input
              type="password"
              testID="cloudflare-token"
              value={token()}
              disabled={blocked()}
              onValueChange={(event) => token.set(event.value.slice(0, 4097))}
            />
            <If when={token().length > 4096}>
              <FieldError>{t("cloudflare.tokenLong")}</FieldError>
            </If>
            <If when={step().kind === "failed"}>
              <FieldError>
                {sharedText(
                  (step() as Extract<ReturnType<typeof step>, { kind: "failed" }>).problem,
                )}
              </FieldError>
            </If>
          </Field>
        </If>
        <If when={step().kind === "account"}>
          <Field>
            <FieldLabel text={sharedText("cloudflare.account")} />
            <WorkspaceChoice
              testID="cloudflare-account"
              title={sharedText("cloudflare.account")}
              value={account() || null}
              items={
                step().kind === "account"
                  ? (step() as Extract<ReturnType<typeof step>, { kind: "account" }>).accounts.map(
                      (a) => ({ value: a.id, label: a.name || a.id }),
                    )
                  : []
              }
              disabled={blocked()}
              onValueChange={(value) => account.set(value)}
            />
          </Field>
        </If>
        <If when={step().kind === "place"}>
          <Field>
            <FieldLabel text={sharedText("cloudflare.place.address")} />
            <WorkspaceChoice
              title={sharedText("cloudflare.place.address")}
              value={zone() || selectedZone()?.id || "workers.dev"}
              items={[
                ...(step().kind === "place"
                  ? (step() as Extract<ReturnType<typeof step>, { kind: "place" }>).zones.map(
                      (z) => ({ value: z.id, label: z.name }),
                    )
                  : []),
                { value: "workers.dev", label: sharedText("cloudflare.place.workersDev") },
              ]}
              disabled={blocked()}
              onValueChange={(value) => zone.set(value)}
            />
          </Field>
          <If
            when={
              step().kind === "place" &&
              (step() as Extract<ReturnType<typeof step>, { kind: "place" }>).zonesDenied
            }
          >
            <FieldDescription>{sharedText("cloudflare.place.zonesDenied")}</FieldDescription>
          </If>
          <If when={selectedZone()}>
            <Field>
              <FieldLabel text={sharedText("cloudflare.place.name")} />
              <Input
                value={name()}
                disabled={blocked()}
                onValueChange={(event) => name.set(event.value.slice(0, 64))}
              />
              <FieldDescription>{selectedZone()?.name ?? ""}</FieldDescription>
            </Field>
          </If>
        </If>
        <If when={step().kind === "deploying"}>
          <Each of={deploySteps(props.relays?.cloudflare?.stage ?? 0)}>
            {(item) => (
              <Text tone={item().at === "next" ? "muted" : "default"}>
                {sharedText(item().key)}
              </Text>
            )}
          </Each>
          <If
            when={
              props.relays?.cloudflare?.stage === CloudflareStage.ANSWERING &&
              props.relays?.cloudflare?.host
            }
          >
            <FieldDescription>
              {sharedText("cloudflare.stage.certificate").replace(
                "{host}",
                props.relays?.cloudflare?.host ?? "",
              )}
            </FieldDescription>
          </If>
          <FieldDescription>{sharedText("cloudflare.background")}</FieldDescription>
        </If>
        <If when={step().kind === "done"}>
          <Text>{sharedText("cloudflare.doneNote")}</Text>
          <If
            when={
              step().kind === "done" &&
              (step() as Extract<ReturnType<typeof step>, { kind: "done" }>).note
            }
          >
            <FieldDescription>
              {sharedText((step() as Extract<ReturnType<typeof step>, { kind: "done" }>).note!)}
            </FieldDescription>
          </If>
        </If>
        <If when={error() || props.error}>
          <FieldError>{error() || props.error}</FieldError>
        </If>
        <If when={props.uncertain && props.onCheck}>
          <Button variant="outline" onPress={() => props.onCheck?.()}>
            {t("devices.checkAgain")}
          </Button>
        </If>
        <View class="flex-row gap-2">
          <Button variant="outline" onPress={props.onClose}>
            {sharedText(
              ["token", "failed", "account", "place"].includes(step().kind)
                ? "dialog.cancel"
                : "cloudflare.close",
            )}
          </Button>
          <If when={["token", "failed", "account", "place"].includes(step().kind)}>
            <Button
              disabled={
                !props.onConnect ||
                blocked() ||
                !validCloudflareToken(token()) ||
                (step().kind === "account" && !account()) ||
                (step().kind === "place" && !place())
              }
              onPress={() => void submit()}
            >
              {sharedText("cloudflare.connectAction")}
            </Button>
          </If>
        </View>
      </View>
    </AgentAppPage>
  );
}
