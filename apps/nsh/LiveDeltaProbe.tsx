import { create, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import type { LogHandler, Remote } from "@openvandra/keywire/state";
import { type Item, ItemSchema, LiveEntrySchema } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { followLive } from "./src/client/live.ts";
import { SessionView } from "./src/views/SessionView.tsx";

const section = (title: string, location: string) =>
  [
    `## ${title}`,
    "",
    "The **northern route** stays above the river.",
    "",
    "| Stop | Distance | Water |",
    "| :--- | ---: | :--- |",
    `| ${location} | 6 km | Spring |`,
    "| Ridge | 9 km | Carry extra |",
    "",
    "- Mark the crossing",
    "- Check the return time",
    "",
    "```ts",
    "const distance = 9;",
    "const hours = distance / 3;",
    "```",
    "",
  ].join("\n");
const trail = (from: number) =>
  Array.from(
    { length: 12 },
    (_, n) =>
      `### Mile ${n + from}\n\nFollow the **blue markers** along the trail. Cross the creek at the stone bridge and stay on the eastern bank until the next sign. Leave time for the climb and check the map before the junction.\n\n`,
  ).join("");
const first = trail(1) + section("Field notes", "Meadow");
const rest = "\n" + trail(13) + section("Return journey", "Willow");
mount(() => {
  let driver!: LogHandler;
  const items = signal<Item[]>([]);
  const running = signal(true);
  const remote = {
    log: (_: string, next: LogHandler) => {
      driver = next;
      return { close() {} };
    },
  } as unknown as Remote;
  const reply = (text: string) =>
    create(ItemSchema, { id: "answer", kind: { case: "agent", value: { text } } });
  const stop = followLive(
    remote,
    "sample",
    (rows) => items.set(rows),
    (error) => {
      throw error;
    },
  );
  cleanup(stop);
  let offset = 0n;
  let body = "";
  const push = (change: MessageInitShape<typeof LiveEntrySchema>["change"]) =>
    driver.entries(
      offset++,
      [toBinary(LiveEntrySchema, create(LiveEntrySchema, { change }))],
      true,
    );
  const whole = (text: string) => {
    body = text;
    push({ case: "whole", value: reply(text) });
  };
  const append = (text: string) => {
    const from = BigInt(new TextEncoder().encode(body).length);
    body += text;
    push({ case: "append", value: { id: "answer", from, text } });
  };
  const finish = () => {
    stop();
    items.set([reply(body)]);
    running.set(false);
  };
  whole("One");
  return (
    <Window id="stream-probe" title="Field guide" defaultSize={{ width: 920, height: 920 }}>
      <View class="flex-1 bg-background text-foreground">
        <View class="flex-row gap-1 p-2">
          <Button testID="add" onPress={() => append(" two")}>
            Append
          </Button>
          <Button testID="grow" onPress={() => append(`${"x".repeat(2040)}🌱end`)}>
            Grow
          </Button>
          <Button testID="replace" onPress={() => whole("Final")}>
            Replace
          </Button>
          <Button testID="notes" onPress={() => whole(first)}>
            Halfway
          </Button>
          <Button testID="extend" onPress={() => append(rest)}>
            Continue
          </Button>
          <Button testID="rewrite" onPress={() => whole(first + "\n**New destination**")}>
            Revise
          </Button>
          <Button
            testID="large"
            onPress={() => whole("## Example\n\n```js\n" + "const i = 7;\n".repeat(2100))}
          >
            Code
          </Button>
          <Button testID="line" onPress={() => append("const tail = 42;\n```\n\n**Done**")}>
            Line
          </Button>
          <Button
            testID="table"
            onPress={() =>
              whole("## Items\n\n| City |\n| --- |\n" + "| Hill |\n".repeat(1010) + "| Harbor |\n")
            }
          >
            Grid
          </Button>
          <Button testID="finish" onPress={finish} disabled={!running()}>
            Finish
          </Button>
        </View>
        <SessionView
          items={items()}
          liveIds={running() ? ["answer"] : []}
          requests={[]}
          running={running()}
          connected
          moreHistory={false}
          loadingHistory={false}
          historyLimited={false}
          onLoadEarlier={() => {}}
        />
      </View>
    </Window>
  );
});
