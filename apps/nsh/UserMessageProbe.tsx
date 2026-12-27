import { create } from "@bufbuild/protobuf";
import { ItemSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { SessionView } from "./src/views/SessionView.tsx";

const user = create(ItemSchema, {
  id: "example-user",
  kind: { case: "user", value: { text: "Example" } },
});
mount(() => {
  const items = signal([user]);
  return (
    <Window id="user-probe" title="User probe">
      <View class="flex-1">
        <Button
          onPress={() =>
            items.set([
              ...items(),
              create(ItemSchema, {
                id: "example-answer",
                kind: { case: "agent", value: { text: "Answer" } },
              }),
            ])
          }
        >
          Update
        </Button>
        <SessionView
          items={items()}
          requests={[]}
          editableIds={["example-user"]}
          onEdit={(id) => {
            void Storage.setItem("fixture-edited", id);
          }}
          running={false}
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
