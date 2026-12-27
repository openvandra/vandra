import {
  AgentAppPage,
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "agentui/native";
import { ConnectionMark } from "./ConnectionMark.tsx";
import { t } from "./messages.ts";
import type { NetworkMachine } from "./NetworkPage.tsx";
import { NodeIcon } from "./NodeIcon.tsx";

export function MachinesPage(props: {
  machines: NetworkMachine[];
  ownId?: string;
  onMachine: (id: string) => void;
}) {
  return (
    <AgentAppPage title={t("network.machines")}>
      <ItemGroup>
        <Each of={props.machines} key={(machine) => machine.id}>
          {(machine) => (
            <Item pressable size="compact" onPress={() => props.onMachine(machine().id)}>
              <ItemMedia variant="icon">
                <NodeIcon os={machine().os} />
              </ItemMedia>
              <ItemContent>
                <ItemTitle text={machine().name} />
                <If when={machine().id === props.ownId}>
                  <ItemDescription>{t("network.here")}</ItemDescription>
                </If>
              </ItemContent>
              <ConnectionMark state={machine().connection} />
            </Item>
          )}
        </Each>
      </ItemGroup>
    </AgentAppPage>
  );
}
