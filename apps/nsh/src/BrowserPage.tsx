import { Uncertain } from "@openvandra/keywire/state";
import { BrowserQuality, BrowserState } from "@vandra/app";
import {
  AgentAppPanelClose,
  AgentAppPanelExpand,
  AgentAppPanelTabBar,
  Button,
  MessageError,
} from "agentui/native";
import { cleanup, computed, effect, lifecycle, Picker, signal } from "nsh";
import { Camera, Microphone } from "vandra-mobile";
import type { NativeBrowser } from "./client/browser.ts";
import { type BrowserCapture, captureBrowserMedia } from "./client/browser-capture.ts";
import { browserInput } from "./client/browser-input.ts";
import { pictureQuality } from "./preferences.ts";
import type { BrowserInstallState } from "./views/BrowserInstall.tsx";
import type { BrowserMediaChoice } from "./views/BrowserMediaPrompt.tsx";
import { RemoteBrowser } from "./views/RemoteBrowser.tsx";

export function BrowserPage(props: {
  client: NativeBrowser;
  panel?: boolean;
  microphone?: BrowserCapture;
  camera?: BrowserCapture;
}) {
  const state = signal(props.client.snapshot);
  cleanup(props.client.watch(state.set));
  const mediaError = signal("");
  const mediaNotice = signal("");
  const dismissedAsk = signal("");
  const files = new Map<string, File>();
  const answeringKeys = signal<ReadonlySet<string>>(new Set());
  const mediaUnknown = signal(false);
  const waiting = new Map<string, AbortController>();
  cleanup(() => {
    for (const controller of waiting.values()) controller.abort();
  });
  let submitted = "";
  const currentAskKey = () => {
    const media = state().media;
    return media?.request.ask ? JSON.stringify([media.tab, media.request.ask]) : "";
  };
  const currentAnswering = () => {
    const key = currentAskKey();
    return !!key && answeringKeys().has(key);
  };
  const authorized = signal<{ tab: string; audio: boolean; video: boolean } | undefined>(undefined);
  const wanted = computed(() => {
    const media = state().media;
    const allow = authorized();
    return lifecycle() === "background" || !media || media.request.ask || allow?.tab !== media.tab
      ? ""
      : JSON.stringify([
          media.tab,
          media.request.sendAudio && allow.audio,
          media.request.sendVideo && allow.video,
        ]);
  });
  effect(() => {
    const key = wanted();
    if (!key) return;
    const [tab, sound, picture] = JSON.parse(key) as [string, boolean, boolean];
    let active = true;
    const stops: (() => void)[] = [];
    cleanup(() => {
      active = false;
      for (const stop of stops) stop();
    });
    for (const [enabled, capture, isVideo] of [
      [sound, props.microphone ?? Microphone, false],
      [picture, props.camera ?? Camera, true],
    ] as const) {
      if (!enabled) continue;
      void captureBrowserMedia(
        capture,
        isVideo,
        (input) => props.client.input(tab, input),
        (cause) => mediaError.set(String(cause)),
      )
        .then((stop) => {
          if (active) stops.push(stop);
          else stop();
        })
        .catch((cause) => mediaError.set(String(cause)));
    }
  });
  let mediaAsk = "";
  effect(() => {
    const media = state().media;
    const next = media?.request.ask ? JSON.stringify([media.tab, media.request.ask]) : "";
    if (next !== mediaAsk) {
      mediaAsk = next;
      if (next) authorized.set(undefined);
      files.clear();
      submitted = "";
      dismissedAsk.set("");
      mediaUnknown.set(false);
      mediaNotice.set("");
      mediaError.set("");
    }
  });
  const pick = async (tab: string, id: string, kind: "audio" | "video") => {
    const result = await Picker.pickFiles({ multiple: false, limit: 1, maxSize: 8 * 1024 * 1024 });
    if (state().media?.tab !== tab || state().media?.request.ask !== id) return;
    const file = result[0]?.file;
    if (!file) return;
    files.set(kind, file);
    return { id: kind, name: file.name };
  };
  effect(() => {
    if (lifecycle() === "background" || !state().media) authorized.set(undefined);
  });
  const allowMedia = async (
    tab: string,
    id: string,
    choice: { audio?: BrowserMediaChoice; video?: BrowserMediaChoice } | null,
  ) => {
    const key = JSON.stringify([tab, id]);
    if (
      submitted === key ||
      state().media?.submitted ||
      answeringKeys().has(key) ||
      state().media?.tab !== tab ||
      state().media?.request.ask !== id
    )
      return;
    const controller = new AbortController();
    waiting.set(key, controller);
    submitted = key;
    answeringKeys.set(new Set([...answeringKeys(), key]));
    const source = (value?: BrowserMediaChoice): File | "device" | undefined => {
      if (!value) return;
      if (value.kind === "default") return "device";
      if (value.kind === "file" && files.has(value.id)) return files.get(value.id);
      throw new Error("The selected media source is no longer available.");
    };
    try {
      const audio = source(choice?.audio),
        video = source(choice?.video);
      await props.client.answerMedia(audio, video, controller.signal);
      const media = state().media;
      if (!controller.signal.aborted && !media?.request.ask)
        mediaNotice.set("Media permission response sent.");
      if (
        controller.signal.aborted ||
        lifecycle() === "background" ||
        media?.tab !== tab ||
        media.request.ask
      )
        return;
      const sound = audio === "device" && media.request.sendAudio;
      const picture = video === "device" && media.request.sendVideo;
      if (sound || picture) authorized.set({ tab, audio: sound, video: picture });
    } catch (cause) {
      if (currentAskKey() === key) {
        authorized.set(undefined);
        if (cause instanceof Uncertain) mediaUnknown.set(true);
        else submitted = "";
        mediaError.set(String(cause));
      }
    } finally {
      waiting.delete(key);
      const next = new Set(answeringKeys());
      next.delete(key);
      answeringKeys.set(next);
    }
  };
  const checkMedia = (tab: string, id: string) => {
    // The live view is the only source of media state. A repeated ask
    // cannot distinguish an unanswered request from an answer in flight.
    const media = props.client.snapshot.media;
    if (media?.tab === tab && media.request.ask === id)
      mediaError.set("The browser still shows this request. Its outcome is unknown.");
  };
  const dismissMedia = () => {
    const key = currentAskKey();
    waiting.get(key)?.abort();
    dismissedAsk.set(key);
  };
  const installation = (): BrowserInstallState | undefined => {
    const current = state();
    if (current.installing) return { state: "checking" };
    if (current.installUnknown) return { state: "failed", uncertain: true, error: current.error };
    if (current.installation?.state === BrowserState.MISSING) return { state: "missing" };
    if (current.installation?.state === BrowserState.DOWNLOADING) return { state: "downloading" };
    return undefined;
  };
  effect(() =>
    props.client.quality(
      {
        auto: BrowserQuality.AUTO,
        "save-data": BrowserQuality.SAVE_DATA,
        sharp: BrowserQuality.SHARP,
      }[pictureQuality()],
    ),
  );
  props.client.select(true);
  if (!state().installation) void props.client.installation();
  cleanup(() => props.client.select(false));
  return (
    <>
      <If when={authorized()}>
        <Button onPress={() => authorized.set(undefined)}>Stop sharing devices</Button>
      </If>
      <If when={mediaNotice()}>
        <MessageError title={mediaNotice()} />
      </If>
      <If when={mediaError()}>
        <MessageError title={mediaError()} />
      </If>
      <If when={currentAskKey() && dismissedAsk() === currentAskKey()}>
        <Button
          testID="browser-media-reopen"
          variant="outline"
          onPress={() => dismissedAsk.set("")}
        >
          {currentAnswering() ? "Media request pending…" : "Show media request"}
        </Button>
      </If>
      <If when={state().installing}>
        <Button variant="outline" onPress={() => props.client.stopInstallationWait()}>
          Stop waiting
        </Button>
      </If>
      <If when={state().error}>
        <MessageError title={state().error} />
      </If>
      <If when={state().error && !state().installation}>
        <Button disabled={state().installing} onPress={() => void props.client.installation()}>
          Check browser
        </Button>
      </If>
      <RemoteBrowser
        tabAppearance={props.panel ? "titlebar" : "line"}
        renderTabBar={props.panel ? (bar) => <AgentAppPanelTabBar content={bar} /> : undefined}
        actions={
          props.panel ? (
            <>
              <AgentAppPanelExpand />
              <AgentAppPanelClose />
            </>
          ) : undefined
        }
        installation={installation()}
        onInstall={() => void props.client.installation(true)}
        onCheckInstall={() => void props.client.installation()}
        commands={state().uncertain?.map((tab) => ({ tab, phase: "uncertain" as const }))}
        onAdoptCurrentTabs={() => props.client.adoptCurrentTabs()}
        mediaRequest={
          state().media?.request.ask &&
          dismissedAsk() !== JSON.stringify([state().media!.tab, state().media!.request.ask])
            ? {
                tab: state().media!.tab,
                id: state().media!.request.ask,
                site:
                  state()
                    .tabs.find((tab) => tab.id === state().media!.tab)
                    ?.pages.at(-1)?.url ?? "Remote page",
                audio: state().media!.request.askAudio,
                video: state().media!.request.askVideo,
                audioDevices: [],
                videoDevices: [],
                pending: currentAnswering(),
                uncertain: mediaUnknown() || (!currentAnswering() && state().media!.submitted),
                error: mediaError(),
              }
            : undefined
        }
        onMediaPickFile={pick}
        onMediaAnswer={(tab, id, choice) => void allowMedia(tab, id, choice)}
        onCheckMedia={checkMedia}
        onDismissMedia={dismissMedia}
        onAbandonMedia={dismissMedia}
        tabs={state().tabs}
        active={state().active}
        panes={state().panes}
        onNew={() => props.client.newTab()}
        onViewChange={(id, view) => void props.client.console(id, !!view.console)}
        onLayout={(layout) => props.client.layout(layout)}
        onNavigate={(tab, page, action) => void props.client.navigate(tab, page.url, action)}
        onReload={(tab) => void props.client.reload(tab)}
        onCopy={(tab, action) => props.client.copy(tab, action === "cut")}
        onInput={(tab, input) => {
          const value = browserInput(input);
          if (value) void props.client.input(tab, value);
        }}
      />
    </>
  );
}
