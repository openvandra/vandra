import { create } from "@bufbuild/protobuf";
import { ItemSchema } from "@vandra/app";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { SessionView } from "../src/views/SessionView.tsx";

mount(() => {
  const history = Array.from({ length: 500 }, (_, index) => [
    create(ItemSchema, {
      id: `q-${index}`,
      kind: { case: "user", value: { text: `Question ${index}` } },
    }),
    create(ItemSchema, {
      id: `a-${index}`,
      kind: { case: "agent", value: { text: `Answer ${index}` } },
    }),
  ]).flat();
  history.push(
    create(ItemSchema, { id: "prompt", kind: { case: "user", value: { text: "Code sample" } } }),
  );
  let text = `\`\`\`ts\n${"console.log(42);\n".repeat(2000)}\`\`\`\n`;
  const items = signal(history);
  let tick = 0;
  const timer = setInterval(() => {
    text += `\nLine ${++tick}\n`;
    items.set([
      ...history,
      create(ItemSchema, { id: "reply", kind: { case: "agent", value: { text } } }),
    ]);
    if (tick % 50 === 0) void Storage.setItem("ticks", String(tick));
    if (tick === 300) clearInterval(timer);
  }, 16);
  cleanup(() => clearInterval(timer));
  let following: boolean | undefined;
  return (
    <View class="flex-1">
      <SessionView
        items={items()}
        requests={[]}
        running
        connected
        moreHistory={false}
        loadingHistory={false}
        historyLimited={false}
        onLoadEarlier={() => {}}
        onFollowChange={(atEnd) => {
          if (following === atEnd) return;
          following = atEnd;
          void Storage.setItem("following", String(atEnd));
        }}
      />
    </View>
  );
});
