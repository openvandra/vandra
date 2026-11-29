// The microphone dictation records from, chosen in this browser: a
// device id, or "" for the system's default input. Device ids are this
// browser's own for this site, so the choice is not shared.
export interface Microphone {
  readonly id: string;
  set(id: string): void;
  subscribe(listener: () => void): () => void;
}

const key = "vandra.microphone";

export function microphone(store?: Pick<Storage, "getItem" | "setItem">): Microphone {
  let id = store?.getItem(key) ?? "";
  const listeners = new Set<() => void>();
  return {
    get id() {
      return id;
    },
    set(next) {
      id = next;
      try {
        store?.setItem(key, next);
      } catch {
        // The choice holds for this page when storage is unavailable.
      }
      for (const l of listeners) l();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

export const chosenMicrophone = microphone(globalThis.localStorage);

// MicrophoneChoice is an input to offer, the default first, id "".
export type MicrophoneChoice = { id: string; label: string };

// microphoneInputs are the inputs devices lists besides the system's
// default, each once, named as microphoneChoices names them.
export function microphoneInputs(
  devices: readonly Pick<MediaDeviceInfo, "kind" | "deviceId" | "label">[],
  numbered: (n: number) => string,
): MicrophoneChoice[] {
  return devices
    .filter(
      (d) =>
        d.kind === "audioinput" &&
        d.deviceId !== "" &&
        d.deviceId !== "default" &&
        d.deviceId !== "communications",
    )
    .map((d, i) => ({ id: d.deviceId, label: d.label || numbered(i + 1) }));
}

// microphoneChoices are the inputs devices lists, after the system's
// default: each once (browsers list the default again, as "default" and
// "communications"), named by its label, or by number where the
// browser keeps labels back until the microphone is allowed. One chosen
// but not listed (unplugged) stays, so the choice still shows.
export function microphoneChoices(
  devices: readonly Pick<MediaDeviceInfo, "kind" | "deviceId" | "label">[],
  chosen: string,
  names: { systemDefault: string; numbered: (n: number) => string; missing: string },
): MicrophoneChoice[] {
  const inputs = microphoneInputs(devices, names.numbered);
  const choices = [{ id: "", label: names.systemDefault }, ...inputs];
  if (chosen && !inputs.some((d) => d.id === chosen)) {
    choices.push({ id: chosen, label: names.missing });
  }
  return choices;
}

// Whether the microphone stays open while Vandra is, so that dictation
// starts at once, chosen in this browser; off until set.
export interface MicrophoneOpen {
  readonly on: boolean;
  set(on: boolean): void;
  subscribe(listener: () => void): () => void;
}

const openKey = "vandra.microphoneOpen";

function microphoneOpen(store?: Pick<Storage, "getItem" | "setItem">): MicrophoneOpen {
  let on = store?.getItem(openKey) === "true";
  const listeners = new Set<() => void>();
  return {
    get on() {
      return on;
    },
    set(next) {
      on = next;
      try {
        store?.setItem(openKey, String(next));
      } catch {
        // The choice holds for this page when storage is unavailable.
      }
      for (const l of listeners) l();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

export const keepMicrophoneOpen = microphoneOpen(globalThis.localStorage);
