import { mount, Storage, Text } from "nsh";
import { resumeOnForeground } from "./src/client/lifecycle.ts";

mount(() => {
  let resumed = 0;
  void Storage.setItem("resumed", "0");
  resumeOnForeground({
    resume: async () => {
      await Storage.setItem("resumed", String(++resumed));
    },
  });
  return <Text>Checking foreground recovery</Text>;
});
