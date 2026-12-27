import { Button, FieldError, Input } from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { shareValue } from "../../../web/src/sessions/shareAddress.ts";
import { sharedText } from "./messages.ts";

export function PasteShare(props: { pending?: boolean; onOpen?: (value: string) => void }) {
  const text = signal("");
  const invalid = signal(false);
  cleanup(() => text.set(""));
  const open = () => {
    if (!props.onOpen || props.pending) return;
    const value = text().length <= 16384 ? shareValue(text()) : undefined;
    if (!value) {
      invalid.set(true);
      return;
    }
    text.set("");
    invalid.set(false);
    props.onOpen(value);
  };
  return (
    <View class="gap-2">
      <View class="flex-row gap-2">
        <Input
          class="flex-1"
          accessibilityLabel={sharedText("guest.paste")}
          placeholder={sharedText("guest.paste")}
          value={text()}
          disabled={props.pending}
          onValueChange={(event) => {
            text.set(event.value.slice(0, 16385));
            invalid.set(false);
          }}
          onSubmit={open}
        />
        <Button
          variant="outline"
          disabled={!props.onOpen || props.pending || !text().trim()}
          onPress={open}
        >
          {sharedText("guest.open")}
        </Button>
      </View>
      <If when={invalid()}>
        <FieldError>{sharedText("guest.pasteInvalid")}</FieldError>
      </If>
    </View>
  );
}
