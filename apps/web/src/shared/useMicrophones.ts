import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { t } from "./messages.ts";
import {
  chosenMicrophone,
  keepMicrophoneOpen,
  type MicrophoneChoice,
  microphoneChoices,
  microphoneInputs,
} from "./microphone.ts";
import { openMicrophone, subscribeMicrophone } from "./recorder.ts";

// useChosenMicrophone is the input dictation records from, "" the default.
export const useChosenMicrophone = () =>
  useSyncExternalStore(chosenMicrophone.subscribe, () => chosenMicrophone.id);

// useMicrophones lists the inputs to choose from as they come and go;
// refresh lists them again, as after the microphone was first allowed,
// when browsers start to give their names.
// inputs are the same without the default or one not connected.
export function useMicrophones(): {
  choices: MicrophoneChoice[];
  inputs: MicrophoneChoice[];
  refresh: () => void;
} {
  const chosen = useChosenMicrophone();
  const [devices, setDevices] = useState<MediaDeviceInfo[]>([]);
  const refresh = useCallback(() => {
    void navigator.mediaDevices
      ?.enumerateDevices()
      .then(setDevices)
      .catch(() => setDevices([]));
  }, []);
  useEffect(() => {
    const media = navigator.mediaDevices;
    if (!media) return;
    refresh();
    media.addEventListener("devicechange", refresh);
    return () => media.removeEventListener("devicechange", refresh);
  }, [refresh]);
  const numbered = (n: number) => t("microphone.numbered", { n: String(n) });
  const choices = microphoneChoices(devices, chosen, {
    systemDefault: t("microphone.default"),
    numbered,
    missing: t("microphone.missing"),
  });
  return { choices, inputs: microphoneInputs(devices, numbered), refresh };
}

// useMicrophoneOpen says whether the microphone stays open while Vandra is.
export const useMicrophoneOpen = () =>
  useSyncExternalStore(keepMicrophoneOpen.subscribe, () => keepMicrophoneOpen.on);

// useMicrophoneReady says whether input is held open now, so that a take
// records at once.
export const useMicrophoneReady = (input: string) =>
  useSyncExternalStore(subscribeMicrophone, () => openMicrophone() === input);
