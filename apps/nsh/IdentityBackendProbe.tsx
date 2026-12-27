import { mount, Storage, Text } from "nsh";
import { shellRecordStore } from "./src/identity.ts";

// Loads the shell's primary record through whichever backend it resolves to.
mount(() => {
  void shellRecordStore("primary")
    .then((store) => store.load())
    .then(
      (value) => Storage.setItem("identity", value ?? "none"),
      (cause) => Storage.setItem("identity", `error: ${String(cause)}`),
    );
  return <Text>Identity backend probe</Text>;
});
