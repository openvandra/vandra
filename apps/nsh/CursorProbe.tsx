import "./src/runtime/message-channel.ts";
import {
  Button,
  Checkbox,
  DropdownMenu,
  DropdownMenuItem,
  Item,
  Label,
  MessageMention,
  MessageMentionLabel,
  Switch,
  Text,
  UserMessage,
} from "agentui/native";
import { Canvas, cleanup, mount, Scroll, Storage, signal, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { AnswerMarkdown, ReplyLinks } from "./src/views/AnswerMarkdown.tsx";
import { WorkspaceTerminal } from "./src/WorkspaceTerminal.tsx";

const local = {
  async workspaceTerminal() {
    let first = true;
    return {
      next: async () => {
        if (!first) return new Promise(() => {});
        first = false;
        return { data: new Uint8Array(), running: true, shell: "Mock" };
      },
      send: async () => {},
      end: () => {},
    };
  },
} as unknown as NativeClient;

const url =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
const chip = (name: string) => `[${name}](${url})`;
const text = [
  "Selectable prose",
  `Before ${chip("Middle")} after this longer selectable sentence.`,
  `${chip("Start")} begins here`,
  `Ends here ${chip("End")}`,
  `# Read ${chip("Heading")}`,
  `| Link |\n|---|\n| ${chip("Table")} |`,
  `- Read ${chip("List")}`,
  "~~~js\nconst sample = true;\n~~~",
].join("\n\n");

mount(() => {
  const client = new NativeClient();
  cleanup(() => void client.close());
  const checked = signal(false);
  let builds = 0;
  let paints = 0;
  function Page() {
    void Storage.setItem("page-builds", String(++builds));
    return (
      <View class="flex-1 gap-3 p-4">
        <ReplyLinks.Provider
          value={{
            state: client.snapshot,
            network: () => undefined,
            open: () => checked.set(true),
          }}
        >
          <AnswerMarkdown text={text} streaming={false} />
          <View testID="wrapped" class="w-48">
            <AnswerMarkdown
              text={`Some words to wrap this line ${chip("Wrapped")}`}
              streaming={false}
            />
          </View>
        </ReplyLinks.Provider>
        <View class="flex-row gap-4">
          <Button testID="action" onPress={() => checked.set(true)}>
            Action
          </Button>
          <Button testID="disabled" disabled onPress={() => checked.set(true)}>
            Disabled
          </Button>
          <Button testID="busy" busy onPress={() => checked.set(true)}>
            Busy
          </Button>
          <Switch
            testID="switch"
            checked={checked()}
            onCheckedChange={(e) => checked.set(e.checked)}
          />
          <Checkbox testID="check" id="agree" />
          <Label htmlFor="agree" text="Linked" />
          <Label text="Unlinked" />
          <Switch testID="blocked" disabled />
          <DropdownMenu trigger={<Button testID="menu">Menu</Button>}>
            <DropdownMenuItem onPress={() => checked.set(true)}>Choose</DropdownMenuItem>
            <DropdownMenuItem disabled onPress={() => checked.set(false)}>
              Unavailable
            </DropdownMenuItem>
          </DropdownMenu>
          <MessageMention>
            <MessageMentionLabel>Inert</MessageMentionLabel>
          </MessageMention>
        </View>
        <Item testID="static-row">
          <Text>Explanation</Text>
        </Item>
        <View class="flex-row gap-2">
          <View testID="blank" class="h-10 flex-1">
            <Canvas
              style={{ width: 12, height: 12 }}
              draw={(ctx) => {
                ctx.fillRect(0, 0, 12, 12);
                void Storage.setItem("sibling-draws", String(++paints));
              }}
            />
          </View>
          <View class="h-10 w-64">
            <UserMessage from={{ label: "Delegate", summary: "Notes" }}>
              <Text>Details</Text>
            </UserMessage>
            <View testID="row-gap" class="h-2 w-8 self-end" />
          </View>
          <Scroll testID="scroll" class="h-10 w-48">
            <Button testID="above" onPress={() => checked.set(true)}>
              Above
            </Button>
            <View testID="below" class="h-48" />
          </Scroll>
        </View>
        <WorkspaceTerminal client={local} connected session="example" />
      </View>
    );
  }
  return <Page />;
});
