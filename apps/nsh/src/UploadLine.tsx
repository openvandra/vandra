import { Button, Text } from "agentui/native";
import { signal, View } from "nsh";
import { type Attached, HELD_FILE_BYTES, Upload } from "./client/files.ts";

/** How far a message's large files are, for the line beside its composer. */
export function uploadLine() {
  type Shown = { name: string; percent: number; upload: Upload };
  const shown = signal<Shown | undefined>(undefined);
  // What is shown, read where nothing is to follow it.
  let now: Shown | undefined;
  const show = (next?: Shown) => {
    now = next;
    shown.set(next);
  };
  return {
    shown,
    /** Follows the files of one message until `done`. */
    start(files: readonly Attached[]) {
      const large = files.some((file) => file.size > HELD_FILE_BYTES);
      const upload: Upload = new Upload((name, share) => {
        if (!large) return;
        const percent = Math.floor(share * 100);
        if (now?.upload !== upload || now.name !== name || now.percent !== percent)
          show({ name, percent, upload });
      });
      return {
        upload,
        done: () => {
          if (now?.upload === upload) show();
        },
      };
    },
  };
}

export function UploadLine(props: {
  line: { shown: () => { name: string; percent: number; upload: Upload } | undefined };
}) {
  return (
    <If when={props.line.shown()}>
      <View testID="upload-line" class="flex-row items-center gap-2 px-4">
        <Text size="sm" tone="muted" class="min-w-0 shrink line-clamp-1">
          {props.line.shown()?.name}
        </Text>
        <Text testID="upload-percent" size="sm" tone="muted" class="flex-1">
          {`${props.line.shown()?.percent ?? 0}%`}
        </Text>
        <Button
          testID="upload-cancel"
          size="sm"
          variant="ghost"
          onPress={() => props.line.shown()?.upload.cancel()}
        >
          Cancel
        </Button>
      </View>
    </If>
  );
}
