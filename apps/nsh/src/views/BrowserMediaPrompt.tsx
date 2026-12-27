import {
  Button,
  Dialog,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Field,
  FieldError,
  FieldLabel,
} from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import { sharedText, t } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export type BrowserMediaChoice =
  | { kind: "default" }
  | { kind: "device"; id: string }
  | { kind: "file"; id: string; name: string };
export type BrowserMediaRequest = {
  id: string;
  tab: string;
  site: string;
  audio: boolean;
  video: boolean;
  audioDevices: readonly { id: string; label: string }[];
  videoDevices: readonly { id: string; label: string }[];
  pending?: boolean;
  uncertain?: boolean;
  error?: string;
};
export function BrowserMediaPrompt(props: {
  request: BrowserMediaRequest;
  onAnswer?: (
    tab: string,
    id: string,
    choice: { audio?: BrowserMediaChoice; video?: BrowserMediaChoice } | null,
  ) => void;
  onPickFile?: (
    tab: string,
    id: string,
    kind: "audio" | "video",
  ) => Promise<{ id: string; name: string } | undefined>;
  onCheck?: (tab: string, id: string) => void;
  onDismiss?: () => void;
  onAbandon?: (tab: string, id: string) => void;
}) {
  const audio = signal<BrowserMediaChoice>({ kind: "default" });
  const video = signal<BrowserMediaChoice>({ kind: "default" });
  const picking = signal(false);
  const error = signal("");
  let live = true;
  let pickGen = 0;
  let requestKey = `${props.request.tab}:${props.request.id}`;
  effect(() => {
    const nextKey = `${props.request.tab}:${props.request.id}`;
    if (nextKey !== requestKey) {
      requestKey = nextKey;
      pickGen++;
      audio.set({ kind: "default" });
      video.set({ kind: "default" });
      picking.set(false);
      error.set("");
    }
  });
  cleanup(() => {
    live = false;
    pickGen++;
  });
  const submitBlocked = () => !!props.request.pending || !!props.request.uncertain;
  const current = (
    choice: BrowserMediaChoice,
    devices: readonly { id: string }[],
  ): BrowserMediaChoice =>
    choice.kind === "device" && !devices.some((device) => device.id === choice.id)
      ? { kind: "default" }
      : choice;
  const answer = (allow: boolean) => {
    if (submitBlocked() || !props.onAnswer) return;
    if (allow && picking()) return;
    props.onAnswer(
      props.request.tab,
      props.request.id,
      allow
        ? {
            ...(props.request.audio ? { audio: current(audio(), props.request.audioDevices) } : {}),
            ...(props.request.video ? { video: current(video(), props.request.videoDevices) } : {}),
          }
        : null,
    );
  };
  const select = async (kind: "audio" | "video", value: string) => {
    if (submitBlocked() || picking()) return;
    const set = kind === "audio" ? audio.set : video.set;
    if (value === "default") set({ kind: "default" });
    else if (value.startsWith("device:")) {
      const id = value.slice(7);
      const devices = kind === "audio" ? props.request.audioDevices : props.request.videoDevices;
      if (devices.some((device) => device.id === id)) set({ kind: "device", id });
    } else if (value === "file" && props.onPickFile) {
      const gen = ++pickGen;
      picking.set(true);
      error.set("");
      try {
        const file = await props.onPickFile(props.request.tab, props.request.id, kind);
        if (live && gen === pickGen && file) set({ kind: "file", ...file });
      } catch (cause) {
        if (live && gen === pickGen)
          error.set(cause instanceof Error ? cause.message : String(cause));
      } finally {
        if (live && gen === pickGen) picking.set(false);
      }
    }
  };
  const value = (choice: BrowserMediaChoice) =>
    choice.kind === "device" ? `device:${choice.id}` : choice.kind;
  const options = (kind: "audio" | "video", choice: BrowserMediaChoice) => {
    const devices = kind === "audio" ? props.request.audioDevices : props.request.videoDevices;
    return [
      { value: "default", label: sharedText("media.default") },
      ...devices
        .slice(0, 64)
        .filter((device) => device.id && device.id !== "default")
        .map((device, index) => ({
          value: `device:${device.id}`,
          label:
            device.label ||
            sharedText("media.numbered")
              .replace("{kind}", sharedText(kind === "audio" ? "media.microphone" : "media.camera"))
              .replace("{n}", String(index + 1)),
        })),
      ...(props.onPickFile
        ? [
            {
              value: "file",
              label: choice.kind === "file" ? choice.name : sharedText("media.file"),
            },
          ]
        : []),
    ];
  };
  const title = () =>
    sharedText(
      props.request.audio && props.request.video
        ? "media.askBoth"
        : props.request.video
          ? "media.askVideo"
          : "media.askAudio",
    ).replace("{site}", props.request.site);
  const closeDialog = () => {
    // Dismissal can stop an existing wait. Start a fresh decline only afterwards.
    const decline = submitBlocked() ? undefined : props.onAnswer;
    const { tab, id } = props.request;
    pickGen++;
    picking.set(false);
    props.onDismiss?.();
    decline?.(tab, id, null);
  };
  return (
    <Dialog
      open
      onOpenChange={(event) => {
        if (!event.open) closeDialog();
      }}
    >
      <DialogHeader>
        <DialogTitle text={title()} />
      </DialogHeader>
      <View class="gap-4">
        <If when={props.request.audio}>
          <Field>
            <FieldLabel text={sharedText("media.microphone")} />
            <WorkspaceChoice
              testID="browser-media-audio"
              title={sharedText("media.microphone")}
              value={value(audio())}
              items={options("audio", audio())}
              disabled={submitBlocked() || picking()}
              onValueChange={(next) => void select("audio", next)}
            />
          </Field>
        </If>
        <If when={props.request.video}>
          <Field>
            <FieldLabel text={sharedText("media.camera")} />
            <WorkspaceChoice
              testID="browser-media-video"
              title={sharedText("media.camera")}
              value={value(video())}
              items={options("video", video())}
              disabled={submitBlocked() || picking()}
              onValueChange={(next) => void select("video", next)}
            />
          </Field>
        </If>
        <If when={props.request.uncertain}>
          <FieldError>{t("devices.uncertain")}</FieldError>
          <View class="flex-row gap-2">
            <If when={props.onCheck}>
              <Button
                variant="outline"
                disabled={props.request.pending}
                onPress={() => props.onCheck?.(props.request.tab, props.request.id)}
              >
                {t("devices.checkAgain")}
              </Button>
            </If>
            <If when={props.onAbandon}>
              <Button
                variant="ghost"
                onPress={() => props.onAbandon?.(props.request.tab, props.request.id)}
              >
                {t("devices.dismiss")}
              </Button>
            </If>
          </View>
        </If>
        <If when={error() || props.request.error}>
          <FieldError>{error() || props.request.error}</FieldError>
        </If>
      </View>
      <DialogFooter>
        <View class="flex-row gap-2">
          <Button
            testID="browser-media-block"
            variant="outline"
            disabled={
              !!props.request.uncertain ||
              (!props.onDismiss && (submitBlocked() || !props.onAnswer))
            }
            onPress={() => {
              if (!submitBlocked() && props.onAnswer) answer(false);
              else closeDialog();
            }}
          >
            {props.request.pending && props.onDismiss
              ? t("devices.dismiss")
              : sharedText("media.block")}
          </Button>
          <Button
            testID="browser-media-allow"
            disabled={submitBlocked() || picking() || !props.onAnswer}
            onPress={() => answer(true)}
          >
            {sharedText("media.allow")}
          </Button>
        </View>
      </DialogFooter>
    </Dialog>
  );
}
