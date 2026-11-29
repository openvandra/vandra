import type { Remote } from "@bowl42/keywire/state";
import { decodeVoice, openDictation, VOICE, type Voice } from "@vandra/app";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ComposerVoice, type ComposerVoiceLabels } from "@/components/composer";
import { timeTake } from "../shared/dictationTimes.ts";
import { type MessageKey, t } from "../shared/messages.ts";
import { chosenMicrophone } from "../shared/microphone.ts";
import { onMac } from "../shared/platform.ts";
import { keepMicrophone, openMicrophone, record, warmMicrophone } from "../shared/recorder.ts";
import {
  useChosenMicrophone,
  useMicrophoneOpen,
  useMicrophoneReady,
  useMicrophones,
} from "../shared/useMicrophones.ts";
import {
  DictationError,
  type DictationReason,
  startTake,
  type Take,
  type Words,
} from "./dictation.ts";
import { warmOnHold } from "./warmOnHold.ts";

// maxLevels is how many recent levels the waveform is given.
const maxLevels = 64;

const reasons: Record<DictationReason, MessageKey> = {
  unavailable: "voice.unavailable",
  tooLong: "voice.tooLong",
  timeout: "voice.timeout",
  behind: "voice.behind",
  failed: "voice.failed",
};

// useVoice is the Network's voice setting as client's Node holds it, or
// undefined while none is set.
export function useVoice(client: Remote | undefined): Voice | undefined {
  const [voice, setVoice] = useState<Voice>();
  useEffect(() => {
    setVoice(undefined);
    if (!client) return;
    const mirror = client.mirror(VOICE, () => {
      if (!mirror.synced) return;
      const row = [...mirror.rows()].find((r) => r.id === VOICE);
      setVoice(row && decodeVoice(row.data));
    });
    return () => mirror.close();
  }, [client]);
  return voice;
}

// The right Option key alone talks from anywhere on a Mac, where it types
// nothing by itself.
const shortcut = onMac() ? "AltRight" : undefined;

// ComposerDictation is the composer's mic: it dictates to client's Node,
// the words showing as they are made out.
export function ComposerDictation({ client, className }: { client: Remote; className?: string }) {
  const [levels, setLevels] = useState<readonly number[]>([]);
  const [words, setWords] = useState<Words>();
  // Why the last take would not start: ComposerVoice reads it from its
  // labels as the start rejects, so it is rendered first.
  const [startError, setStartError] = useState<{ message: string | undefined; n: number }>({
    message: undefined,
    n: 0,
  });
  const [failed, setFailed] = useState<string>();
  const take = useRef<Take | undefined>(undefined);
  const mounted = useRef(true);
  const rendered = useRef<(() => void)[]>([]);
  const heard = useRef<number[]>([]);
  const frame = useRef(0);

  // Each render's commit lets those waiting for one go on.
  useLayoutEffect(() => {
    for (const resolve of rendered.current.splice(0)) resolve();
  });
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      cancelAnimationFrame(frame.current);
      take.current?.cancel();
      take.current = undefined;
    };
  }, []);

  // Kept open while chosen, so that a take starts at once.
  const input = useChosenMicrophone();
  const keepOpen = useMicrophoneOpen();
  const ready = useMicrophoneReady(input);
  const { inputs, refresh } = useMicrophones();
  useEffect(() => (keepOpen ? keepMicrophone(input) : undefined), [keepOpen, input]);

  // A finger held on the composer is likely a take: the microphone opens
  // while the hold is recognised, not after. A tap, to type, does not
  // open it.
  const button = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const composer = button.current?.closest<HTMLElement>("[data-slot=composer]");
    if (!composer) return;
    return warmOnHold(composer, () => warmMicrophone(input));
  }, [input]);

  const say = (message: string | undefined) =>
    new Promise<void>((resolve) => {
      rendered.current.push(resolve);
      setStartError((s) => ({ message, n: s.n + 1 }));
    });
  const onLevel = (level: number) => {
    heard.current.push(level);
    if (heard.current.length > maxLevels) heard.current.splice(0, heard.current.length - maxLevels);
    if (frame.current) return;
    frame.current = requestAnimationFrame(() => {
      frame.current = 0;
      setLevels([...heard.current]);
    });
  };
  const reset = () => {
    take.current = undefined;
    heard.current = [];
    setLevels([]);
    setWords(undefined);
  };

  const start = async () => {
    take.current?.cancel();
    reset();
    setFailed(undefined);
    setWords({ text: "", interim: "" });
    const mark = timeTake({ input: input !== "", open: openMicrophone() === input });
    try {
      const started = await startTake({
        open: () => openDictation(client).finally(() => mark("channel")),
        record: (onChunk, onLevel) => record(onChunk, onLevel, input, mark),
        onWords: (w) => {
          mark(w.text || w.interim ? "words" : "empty");
          if (mounted.current) setWords(w);
        },
        onLevel,
      });
      mark("started");
      if (!mounted.current) return started.cancel();
      take.current = started;
    } catch (e) {
      reset();
      await say(e instanceof DictationError ? t(reasons[e.reason]) : undefined);
      throw e;
    }
  };
  const finish = async () => {
    const current = take.current;
    if (!current) throw new DictationError("failed");
    try {
      const text = await current.finish();
      reset();
      return text;
    } catch (e) {
      setFailed(t(reasons[e instanceof DictationError ? e.reason : "failed"]));
      throw e;
    }
  };
  const cancel = () => {
    take.current?.cancel();
    reset();
  };

  return (
    <ComposerVoice
      ref={button}
      className={className}
      onStart={start}
      // A pointer coming to it opens the microphone ahead of the press.
      onPointerEnter={(e) => e.pointerType === "mouse" && warmMicrophone(input)}
      onFinish={finish}
      onCancel={cancel}
      levels={levels}
      {...(words ? { transcript: words.text, interim: words.interim } : {})}
      maxDuration={120}
      inputs={inputs}
      input={input}
      onInputChange={(id) => chosenMicrophone.set(id)}
      onInputsOpen={refresh}
      {...(shortcut ? { shortcut } : {})}
      ready={ready}
      holdToTalk
      labels={
        {
          record: t("voice.record"),
          recording: t("voice.recording"),
          cancel: t("voice.cancel"),
          finish: t("voice.finish"),
          listening: t("voice.listening"),
          failed: failed ?? t("voice.failed"),
          retry: t("voice.retry"),
          slide: t("voice.slide"),
          escape: t("voice.escape"),
          release: t("voice.release"),
          left: (n) => t("voice.left", { n: String(n) }),
          denied: t("voice.denied"),
          noMicrophone: t("voice.noMicrophone"),
          unavailable: startError.message ?? t("voice.noStart"),
          dismiss: t("voice.dismiss"),
          input: t("voice.input"),
          systemDefault: t("microphone.default"),
          unnamedInput: (n) => t("microphone.numbered", { n: String(n) }),
          shortcut: t("voice.shortcut"),
          ready: t("voice.ready"),
          starting: t("voice.starting"),
          releaseToSend: t("voice.releaseToSend"),
          edit: t("voice.edit"),
          releaseToEdit: t("voice.releaseToEdit"),
        } satisfies ComposerVoiceLabels
      }
    />
  );
}
