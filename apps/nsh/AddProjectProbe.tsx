import { create } from "@bufbuild/protobuf";
import { Failure } from "@openvandra/keywire/state";
import { DirectoriesSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { AddProject } from "./src/AddProject.tsx";
import type { NativeClient } from "./src/client/client.ts";

const tree: Record<string, string[]> = {
  "/work/sample": ["app", "notes"],
  "/work/sample/app": ["source"],
  "/work/sample/app/source": [],
  "/work/sample/notes": [],
};
const added: string[] = [];
const client = {
  listFolders: async (typed: string, hidden: boolean, node: string) => {
    const path = typed || "/work/sample";
    if (node !== "synthetic" || !tree[path]) throw new Failure("not_found", "no such directory");
    return create(DirectoriesSchema, {
      path,
      home: "/work/sample",
      dirs: [...tree[path], ...(hidden ? [".kept"] : [])].map((name) => ({ name })),
    });
  },
  addProject: async (path: string, node: string) => {
    added.push(`${node}:${path}`);
    if (added.length === 1) throw new Error("The Node refused it once.");
    void Storage.setItem("added", added.join(" "));
    return path;
  },
} as unknown as NativeClient;

mount(() => {
  const open = signal(false);
  return (
    <Window id="add-project" title="Add project">
      <View class="flex-1 bg-background">
        <Button testID="open-folders" onPress={() => open.set(true)}>
          Open
        </Button>
        <If when={open()}>
          <AddProject
            client={client}
            node="synthetic"
            nodeName="Sample machine"
            onClose={() => open.set(false)}
          />
        </If>
      </View>
    </Window>
  );
});
