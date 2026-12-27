import { Button } from "agentui/native";
import { effect, mount, Storage } from "nsh";
import { managedNode } from "./src/managed-node.ts";

mount(() => {
  let starts = 0;
  const network = managedNode(undefined, {
    exists: async () => true,
    start: async () => {
      await Storage.setItem("starts", String(++starts));
      return "synthetic-key";
    },
    stop: async () => {},
    status: async () => "running",
  });
  effect(() => {
    void Storage.setItem(
      "startup",
      JSON.stringify({ busy: network.busy(), exists: network.exists(), owned: network.owned() }),
    );
  });
  return <Button onPress={() => void network.start("")}>Start saved Network</Button>;
});
