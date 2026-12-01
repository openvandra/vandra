import { type BrowserInput, type BrowserMedia, BrowserMediaSource } from "@vandra/app";
import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { t } from "../shared/messages.ts";
import {
  type Capture,
  captureAudio,
  captureVideo,
  devicesOf,
  type MediaDevice,
  parts,
} from "./mediaCapture.ts";
import { mediaAnswer, mediaChunk, mediaFile } from "./remoteInput.ts";

// A choice of where a page's sound or picture comes from: a device by
// its id, the device the system picks, or a file.
const SYSTEM = "system";
const FILE = "file";
const remembered = (video: boolean) => `vandra.media.${video ? "camera" : "microphone"}`;

type Choice = { device?: string | undefined; file?: File | undefined };

// MediaBridge asks, for a page of the Node's machine or network that
// asks for a microphone or camera, which of this device's to give it, or
// a file; then sends what they hear and see while the Node asks.
export function MediaBridge({
  state,
  send,
  site,
}: {
  state: BrowserMedia | undefined;
  send: ((input: BrowserInput) => void) | undefined;
  site: string;
}) {
  const chosen = useRef<{ audio?: string | undefined; video?: string | undefined }>({});
  const answer = async (
    ask: BrowserMedia,
    audio: Choice | undefined,
    video: Choice | undefined,
  ) => {
    if (!send) return;
    const source = async (c: Choice | undefined, isVideo: boolean) => {
      if (!c) return BrowserMediaSource.UNSPECIFIED;
      if (!c.file) {
        chosen.current[isVideo ? "video" : "audio"] = c.device;
        return BrowserMediaSource.DEVICE;
      }
      for await (const p of parts(c.file)) send(mediaFile(isVideo, c.file.type, p.data, p.last));
      return BrowserMediaSource.FILE;
    };
    const a = await source(ask.askAudio ? audio : undefined, false);
    const v = await source(ask.askVideo ? video : undefined, true);
    send(mediaAnswer(ask.ask, a, v));
  };
  useCapture(!!state?.sendAudio && send, (to) =>
    captureAudio(chosen.current.audio, (data, rate) => to(mediaChunk(data, false, rate))),
  );
  useCapture(!!state?.sendVideo && send, (to) =>
    captureVideo(chosen.current.video, (jpeg) => to(mediaChunk(jpeg, true))),
  );
  if (!state?.ask || !send) return null;
  return (
    <MediaPrompt
      key={state.ask}
      ask={state}
      site={site}
      onAnswer={(audio, video) => void answer(state, audio, video)}
    />
  );
}

// useCapture runs start, sending to to, while to is there.
function useCapture(
  to: false | undefined | ((input: BrowserInput) => void),
  start: (to: (input: BrowserInput) => void) => Promise<Capture>,
) {
  const begin = useRef(start);
  begin.current = start;
  useEffect(() => {
    if (!to) return;
    let alive = true;
    let capture: Capture | undefined;
    begin.current(to).then(
      (c) => {
        if (alive) capture = c;
        else c.stop();
      },
      () => {},
    );
    return () => {
      alive = false;
      capture?.stop();
    };
  }, [to]);
}

function MediaPrompt({
  ask,
  site,
  onAnswer,
}: {
  ask: BrowserMedia;
  site: string;
  onAnswer: (audio: Choice | undefined, video: Choice | undefined) => void;
}) {
  const [audio, setAudio] = useState<Choice>({
    device: localStorage.getItem(remembered(false)) ?? undefined,
  });
  const [video, setVideo] = useState<Choice>({
    device: localStorage.getItem(remembered(true)) ?? undefined,
  });
  const title =
    ask.askAudio && ask.askVideo
      ? "media.askBoth"
      : ask.askVideo
        ? "media.askVideo"
        : "media.askAudio";
  const allow = () => {
    for (const [isVideo, c] of [
      [false, audio],
      [true, video],
    ] as const) {
      if (c.device) localStorage.setItem(remembered(isVideo), c.device);
      else if (!c.file) localStorage.removeItem(remembered(isVideo));
    }
    onAnswer(audio, video);
  };
  return (
    <Dialog open onOpenChange={(open) => !open && onAnswer(undefined, undefined)}>
      <DialogContent closeLabel={t("markdown.close")}>
        <DialogHeader>
          <DialogTitle>{t(title, { site })}</DialogTitle>
        </DialogHeader>
        <FieldGroup>
          {ask.askAudio && <SourceField video={false} value={audio} onChange={setAudio} />}
          {ask.askVideo && <SourceField video value={video} onChange={setVideo} />}
        </FieldGroup>
        <DialogFooter>
          <Button variant="outline" onClick={() => onAnswer(undefined, undefined)}>
            {t("media.block")}
          </Button>
          <Button onClick={allow}>{t("media.allow")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// SourceField is the choice of a microphone, or with video a camera:
// this device's, or a file played over and over.
function SourceField({
  video,
  value,
  onChange,
}: {
  video: boolean;
  value: Choice;
  onChange: (c: Choice) => void;
}) {
  const [devices, setDevices] = useState<MediaDevice[]>([]);
  const picker = useRef<HTMLInputElement>(null);
  useEffect(() => {
    let alive = true;
    void devicesOf(video).then((d) => alive && setDevices(d));
    return () => {
      alive = false;
    };
  }, [video]);
  const kind = t(video ? "media.camera" : "media.microphone");
  const named = (d: MediaDevice) =>
    /^\d+$/.test(d.label) ? t("media.numbered", { kind, n: d.label }) : d.label;
  const known = devices.some((d) => d.id === value.device);
  const current = value.file ? FILE : known ? (value.device ?? SYSTEM) : SYSTEM;
  const items = [
    { value: SYSTEM, label: t("media.default") },
    ...devices
      .filter((d) => d.id && d.id !== "default")
      .map((d) => ({ value: d.id, label: named(d) })),
    { value: FILE, label: value.file?.name ?? t("media.file") },
  ];
  const id = video ? "media-camera" : "media-microphone";
  return (
    <Field>
      <FieldLabel htmlFor={id}>{kind}</FieldLabel>
      <Select
        items={items}
        value={current}
        onValueChange={(v) => {
          if (v === FILE) picker.current?.click();
          else onChange({ device: v && v !== SYSTEM ? v : undefined });
        }}
      >
        <SelectTrigger id={id}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {items.map((i) => (
            <SelectItem key={i.value} value={i.value}>
              {i.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <input
        ref={picker}
        type="file"
        hidden
        accept={video ? "video/*" : "audio/*"}
        onChange={(e) => {
          const file = e.target.files?.[0];
          if (file) onChange({ file });
          e.target.value = "";
        }}
      />
    </Field>
  );
}
