import { create } from "@bufbuild/protobuf";
import { ItemSchema } from "@vandra/app";
import { mount, Storage, View } from "nsh";
import { SessionView } from "./src/views/SessionView.tsx";

mount(() => (
  <View class="flex-1">
    <SessionView
      items={[
        create(ItemSchema, {
          id: "answer",
          kind: { case: "agent", value: { text: "Open [example.ts](/code/app/example.ts#L3)." } },
        }),
      ]}
      requests={[]}
      running={false}
      connected
      moreHistory={false}
      loadingHistory={false}
      historyLimited={false}
      onLoadEarlier={() => {}}
      onShowLocalPath={(path) => void Storage.setItem("shown-path", path)}
    />
  </View>
));
