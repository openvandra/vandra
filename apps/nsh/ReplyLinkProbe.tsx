import "./src/runtime/message-channel.ts";
import { formatInvite } from "@vandra/app";
import { cleanup, mount, Storage, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { AnswerMarkdown, ReplyLinks } from "./src/views/AnswerMarkdown.tsx";

const session =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
const invite = formatInvite({
  network: "a".repeat(52),
  id: "a".repeat(26),
  key: `${"b".repeat(51)}a`,
  secret: "a".repeat(52),
  at: "https://node.example.test",
});
const twin = `https://node.example.test/#/${invite.slice("vandra://".length)}`;
function row(name: string) {
  return `[Join${name}](${invite}) [Pair${name}](${twin}) [Chat${name}](${session})`;
}
const body = [
  `# ${row("Heading")}`,
  row("Body"),
  `- ${row("List")}`,
  `| Links |\n|---|\n| ${row("Table")} |`,
  "Read this[^1].",
  `[^1]: ${row("Note")}`,
].join("\n\n");

mount(() => {
  const client = new NativeClient();
  cleanup(() => void client.close());
  let visits = 0;
  return (
    <View class="flex-1">
      <ReplyLinks.Provider
        value={{
          state: client.snapshot,
          network: () => undefined,
          open: (target) => void Storage.setItem("reply-visit", `${++visits}/${target.session}`),
        }}
      >
        <AnswerMarkdown text={body} streaming={false} />
      </ReplyLinks.Provider>
    </View>
  );
});
