import { Uncertain } from "@openvandra/keywire/state";
import { CloudflareState, type Relays } from "@vandra/app";
import {
  AgentAppPage,
  Badge,
  Button,
  DropdownMenu,
  DropdownMenuItem,
  FieldError,
  IconButton,
  Input,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
  StatusMark,
  Text,
} from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import { relayOrigin } from "../shared/cloudflare.ts";
import { MAX_RELAYS, moveUp, relayDuration, validateRelay } from "../shared/relays.ts";
import { sharedText } from "./messages.ts";

export function RelayPage(props: {
  relays?: Relays;
  offeredRelay?: string;
  onOfferRead?: () => void;
  pending?: boolean;
  error?: string;
  onChange?: (urls: string[]) => Promise<void>;
  onCloudflare?: () => void;
  onDisconnectCloudflare?: (deleteWorker: boolean) => Promise<void>;
}) {
  const typed = signal("");
  const error = signal("");
  effect(() => {
    if (!props.offeredRelay) return;
    typed.set(props.offeredRelay);
    error.set("");
    props.onOfferRead?.();
  });
  const pendingSlots = signal<ReadonlySet<string>>(new Set());
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });
  const slotBusy = (key: string) =>
    !props.relays || props.relays.fixed || !!props.pending || pendingSlots().has(key);
  const workerDisabled = (url: string) =>
    slotBusy(`worker:${url}`) ||
    !props.onDisconnectCloudflare ||
    props.relays?.cloudflare?.state === CloudflareState.DEPLOYING;
  const save = async (key: string, urls: string[], added = false) => {
    if (slotBusy(key) || !props.onChange) return;
    const submitted = typed();
    const next = new Set(pendingSlots());
    next.add(key);
    pendingSlots.set(next);
    error.set("");
    try {
      await props.onChange(urls);
      if (!disposed && added && typed() === submitted) typed.set("");
    } catch (cause) {
      if (!disposed && !(cause instanceof Uncertain))
        error.set(cause instanceof Error ? cause.message : String(cause));
    } finally {
      if (!disposed) {
        const after = new Set(pendingSlots());
        after.delete(key);
        pendingSlots.set(after);
      }
    }
  };
  const add = () => {
    const value = typed().trim();
    const invalid = validateRelay(value, props.relays?.urls ?? []);
    if (invalid) {
      error.set(sharedText(invalid));
      return;
    }
    if ((props.relays?.urls.length ?? 0) >= MAX_RELAYS) return;
    void save("add", [...(props.relays?.urls ?? []), value], true);
  };
  return (
    <AgentAppPage title={sharedText("relay.title")} description={sharedText("relay.description")}>
      <If when={props.relays} else={<Text tone="muted">{sharedText("session.loading")}</Text>}>
        <ItemGroup>
          <Each of={props.relays?.urls ?? []}>
            {(url, index) => {
              const state = () => props.relays?.states.find((entry) => entry.url === url());
              const managed = () => {
                const origin = props.relays && relayOrigin(props.relays, index());
                return origin?.kind === "cloudflare" && origin.managed;
              };
              const status = () => {
                const current = state();
                if (!current?.connected)
                  return current?.lastError || sharedText("relay.connecting");
                return [
                  sharedText("relay.connected"),
                  relayDuration(current.sinceMs),
                  current.rttMs ? `${current.rttMs} ms` : "",
                ]
                  .filter(Boolean)
                  .join(" · ");
              };
              const disconnect = async (deleteWorker: boolean) => {
                const key = `worker:${url()}`;
                if (!props.onDisconnectCloudflare || workerDisabled(url())) return;
                const next = new Set(pendingSlots());
                next.add(key);
                pendingSlots.set(next);
                error.set("");
                try {
                  await props.onDisconnectCloudflare(deleteWorker);
                } catch (cause) {
                  if (!disposed) error.set(cause instanceof Error ? cause.message : String(cause));
                } finally {
                  if (!disposed) {
                    const after = new Set(pendingSlots());
                    after.delete(key);
                    pendingSlots.set(after);
                  }
                }
              };
              return (
                <Item size="compact">
                  <ItemMedia>
                    <StatusMark
                      tone={
                        state()?.connected
                          ? "success"
                          : state()?.lastError
                            ? "destructive"
                            : "neutral"
                      }
                      label={status()}
                    />
                  </ItemMedia>
                  <ItemContent>
                    <ItemTitle text={url()} />
                    <ItemDescription>{status()}</ItemDescription>
                  </ItemContent>
                  <ItemActions>
                    <If
                      when={
                        props.relays && relayOrigin(props.relays, index()).kind === "cloudflare"
                      }
                    >
                      <Badge variant="secondary">{sharedText("relay.cloudflare")}</Badge>
                    </If>
                    <If when={index() > 0}>
                      <IconButton
                        variant="ghost"
                        icon="ArrowUp01"
                        label={sharedText("relay.up").replace("{url}", url())}
                        disabled={slotBusy(`up:${url()}`) || !props.onChange}
                        onPress={() =>
                          void save(`up:${url()}`, moveUp(props.relays!.urls, index()))
                        }
                      />
                    </If>
                    <If when={!managed()}>
                      <IconButton
                        variant="ghost"
                        icon="Cancel01"
                        label={sharedText("relay.remove").replace("{url}", url())}
                        disabled={slotBusy(`remove:${url()}`) || !props.onChange}
                        onPress={() =>
                          void save(
                            `remove:${url()}`,
                            props.relays!.urls.filter((_, i) => i !== index()),
                          )
                        }
                      />
                    </If>
                    <If when={managed() && props.onDisconnectCloudflare}>
                      <DropdownMenu
                        trigger={
                          <Button
                            testID="relay-worker-menu"
                            variant="ghost"
                            size="sm"
                            disabled={workerDisabled(url())}
                          >
                            {sharedText("relay.remove").replace("{url}", url())}
                          </Button>
                        }
                      >
                        <DropdownMenuItem onPress={() => void disconnect(false)}>
                          {sharedText("relay.removeRelay")}
                        </DropdownMenuItem>
                        <DropdownMenuItem onPress={() => void disconnect(true)}>
                          {sharedText("relay.deleteWorker")}
                        </DropdownMenuItem>
                      </DropdownMenu>
                    </If>
                  </ItemActions>
                </Item>
              );
            }}
          </Each>
        </ItemGroup>
        <If when={!props.relays?.fixed && (props.relays?.urls.length ?? 0) < MAX_RELAYS}>
          <View class="flex-row gap-2">
            <Input
              testID="relay-url"
              value={typed()}
              placeholder="wss://relay.example.com/"
              disabled={!props.relays || props.relays.fixed || !props.onChange}
              onValueChange={(event) => {
                typed.set(event.value.slice(0, 121));
                error.set("");
              }}
              onSubmit={add}
            />
            <Button
              testID="relay-add"
              variant="outline"
              disabled={slotBusy("add") || !props.onChange}
              onPress={add}
            >
              {sharedText("relay.add")}
            </Button>
          </View>
        </If>
        <If when={props.onCloudflare && !props.relays?.fixed}>
          <Button
            testID="relay-cloudflare"
            variant="outline"
            disabled={!props.relays || props.relays.fixed}
            onPress={props.onCloudflare}
          >
            {sharedText("relay.cloudflare")}
          </Button>
        </If>
        <If when={error() || props.error}>
          <FieldError>{error() || props.error}</FieldError>
        </If>
      </If>
    </AgentAppPage>
  );
}
