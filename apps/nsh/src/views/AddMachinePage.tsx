import type { Invite, RelayState } from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Button,
  CodeBlock,
  CodeBlockContent,
  CopyButton,
  FieldError,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import {
  downloads,
  installCommand,
  type JoinWay,
  joinWays,
} from "../../../web/src/sessions/addMachine.ts";
import { linkHost } from "../../../web/src/sessions/devices.ts";
import { sharedText } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

// wayName names a way in the choice: a relay by its host and port.
function wayName(way: JoinWay): string {
  if (way.kind === "lan") return sharedText("add.lan");
  if (way.kind === "site") return linkHost(way.link);
  return URL.canParse(way.relay) ? new URL(way.relay).host : way.relay;
}

export function AddMachinePage(props: {
  invite?: Invite;
  relays?: readonly RelayState[];
  now: number;
  error?: string;
  onNewInvite?: () => void;
  onOpenUrl?: (url: string) => void;
}) {
  const system = signal("mac");
  const expired = () => !!props.invite && Number(props.invite.expiresMs) <= props.now;
  const chosen = signal("");
  const ways = () =>
    props.invite && !expired() ? joinWays(props.invite.links, props.relays ?? []) : [];
  const way = () => ways().find((entry) => entry.key === chosen()) ?? ways()[0];
  const link = () => way()?.link;
  const Through = () => (
    <If when={ways().length > 1}>
      <WorkspaceChoice
        title={sharedText("add.through")}
        value={way()?.key ?? ""}
        items={ways().map((entry) => ({ value: entry.key, label: wayName(entry) }))}
        onValueChange={chosen.set}
      />
    </If>
  );
  return (
    <AgentAppPage title={sharedText("nodes.add")}>
      <Tabs value={system()} onValueChange={({ value }) => system.set(value)}>
        <TabsList>
          <TabsTrigger value="mac">Mac</TabsTrigger>
          <TabsTrigger value="windows">Windows</TabsTrigger>
          <TabsTrigger value="linux">Linux</TabsTrigger>
        </TabsList>
        <TabsContent value="mac">
          <AgentAppProjectSection title={`1 · ${sharedText("add.download")}`}>
            <Button
              variant="outline"
              disabled={!props.onOpenUrl}
              onPress={() => props.onOpenUrl?.(downloads.mac)}
            >
              {sharedText("add.downloadMac")}
            </Button>
          </AgentAppProjectSection>
        </TabsContent>
        <TabsContent value="windows">
          <AgentAppProjectSection title={`1 · ${sharedText("add.download")}`}>
            <View class="flex-row gap-2">
              <Button
                variant="outline"
                disabled={!props.onOpenUrl}
                onPress={() => props.onOpenUrl?.(downloads.windowsAmd64)}
              >
                x64
              </Button>
              <Button
                variant="outline"
                disabled={!props.onOpenUrl}
                onPress={() => props.onOpenUrl?.(downloads.windowsArm64)}
              >
                ARM64
              </Button>
            </View>
          </AgentAppProjectSection>
        </TabsContent>
        <TabsContent value="linux">
          <AgentAppProjectSection title={`1 · ${sharedText("add.run")}`}>
            <Through />
            <If when={link()} else={<Text tone="muted">{sharedText("add.noLink")}</Text>}>
              <CodeBlock>
                <CodeBlockContent text={link() ? installCommand(link()!) : ""} />
              </CodeBlock>
              <CopyButton value={link() ? installCommand(link()!) : ""} />
              <Text size="xs" tone="muted">
                {sharedText("add.runNote")}
              </Text>
            </If>
          </AgentAppProjectSection>
        </TabsContent>
      </Tabs>
      <If when={system() !== "linux"}>
        <AgentAppProjectSection title={`2 · ${sharedText("add.open")}`}>
          <Text tone="muted">{sharedText("add.nearby")}</Text>
          <Through />
          <If when={link()}>
            <CodeBlock>
              <CodeBlockContent text={link() ?? ""} />
            </CodeBlock>
            <CopyButton
              value={link() ?? ""}
              showLabel
              labels={{
                copy: sharedText("devices.copyLink"),
                copied: sharedText("devices.copied"),
                failed: sharedText("devices.copyFailed"),
              }}
            />
          </If>
        </AgentAppProjectSection>
      </If>
      <If when={props.error}>
        <FieldError>{props.error}</FieldError>
      </If>
      <If when={props.invite}>
        <Text size="xs" tone="muted">
          {expired()
            ? sharedText("add.expired")
            : sharedText("add.until").replace(
                "{time}",
                new Date(Number(props.invite!.expiresMs)).toLocaleTimeString(),
              )}
        </Text>
      </If>
      <If when={props.onNewInvite}>
        <Button variant="outline" size="sm" onPress={props.onNewInvite}>
          {sharedText("add.newInvite")}
        </Button>
      </If>
      <AgentAppProjectSection
        title={`${system() === "linux" ? "2" : "3"} · ${sharedText(system() === "linux" ? "add.approvePrinted" : "add.approve")}`}
      >
        <Text tone="muted">{sharedText("pairing.hint")}</Text>
      </AgentAppProjectSection>
    </AgentAppPage>
  );
}
