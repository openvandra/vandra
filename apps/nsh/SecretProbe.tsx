import { create } from "@bufbuild/protobuf";
import { RequestSchema } from "@vandra/app";
import { mount, Storage, signal, Text, View } from "nsh";
import { Button } from "nsh/base";
import { SecretView } from "./src/views/SecretView.tsx";

// Two cards one after the other, as when a second request follows the first.
function SecretProbe() {
  const open = signal<string[]>(["first"]);
  const accepted = signal(false);
  const ask = (id: string) =>
    create(RequestSchema, {
      id,
      kind: {
        case: "secret",
        value: {
          label: "Synthetic token",
          reason: "To read the synthetic build.",
          fields: [{ name: "token", label: "Token" }],
        },
      },
    });
  return (
    <View class="flex-1">
      <Each of={open()} key={(id) => id}>
        {(id) => (
          <SecretView
            request={ask(id())}
            connected
            pending={false}
            accepted={accepted()}
            uncertain={false}
            error=""
            onAnswer={(values) => {
              void Storage.setItem(`given-${id()}`, JSON.stringify(values));
              accepted.set(true);
            }}
          />
        )}
      </Each>
      <Button testID="again" onPress={() => accepted.set(false)}>
        <Text>Again</Text>
      </Button>
      <Button
        testID="next"
        onPress={() => {
          accepted.set(false);
          open.set(open()[0] === "first" ? ["second"] : ["first"]);
        }}
      >
        <Text>Next</Text>
      </Button>
    </View>
  );
}

mount(() => <SecretProbe />);
