import { mount, Storage, Text } from "nsh";
import { shellIdentityStore } from "./src/identity.ts";

mount(() => {
  const store = shellIdentityStore();
  void store.load().catch(async () => {
    try {
      const saved = await store.load();
      await Storage.setItem("retry", saved ? "present" : "absent");
    } catch {
      await Storage.setItem("retry", "failed");
    }
  });
  return <Text>Checking identity recovery</Text>;
});
