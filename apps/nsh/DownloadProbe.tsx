import { Button, Text } from "agentui/native";
import { mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { saveFile } from "./src/save-file.ts";
import { shareFile, sweepShares } from "./src/share-file.ts";

mount(() => {
  void sweepShares();
  const status = signal("Ready");
  const file = {
    name: "synthetic.txt",
    data: new TextEncoder().encode("Synthetic attachment bytes."),
  };
  const run = async (kind: "save" | "share") => {
    status.set("Waiting");
    try {
      const result = await (kind === "save" ? saveFile(file) : shareFile(file));
      status.set(String(result));
      console.log("RESULT", kind, result);
    } catch (error) {
      status.set(String(error));
      console.log("ERROR", String(error));
    }
  };
  return (
    <Window titleBar={{ style: "hidden" }} id="synthetic-download" title="Synthetic download probe">
      <View class="flex-1 bg-background p-4 gap-4">
        <Text>{status()}</Text>
        <Button onPress={() => void run("save")}>Save synthetic file</Button>
        <Button onPress={() => void run("share")}>Share synthetic file</Button>
      </View>
    </Window>
  );
});
