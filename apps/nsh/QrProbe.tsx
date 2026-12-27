import { Button, Text } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { QrScanner } from "vandra-mobile";

mount(() => {
  const result = signal("");
  return (
    <View class="flex-1 p-6 gap-4">
      <Button
        onPress={() => {
          void QrScanner.scan()
            .then((value) => {
              result.set(value === null ? "Cancelled" : "Scanned");
              return Storage.setItem("scan", value === null ? "cancelled" : "scanned");
            })
            .catch((error) => {
              result.set(String(error));
              return Storage.setItem("scan", String(error));
            });
        }}
      >
        Scan
      </Button>
      <Text>{result()}</Text>
    </View>
  );
});
