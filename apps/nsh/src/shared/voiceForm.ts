import { type Voice, VoiceEngineKind, type VoiceSetting } from "@vandra/app";

export type VoiceEngine = "off" | "volc" | "ws";
// VolcSignIn is how Volcengine is signed in to: an API key, or the older
// app key and access key.
export type VolcSignIn = "key" | "access";

// VoiceForm is the voice settings as edited; secrets empty keep the held.
export type VoiceForm = {
  engine: VoiceEngine;
  signIn: VolcSignIn;
  apiKey: string;
  appKey: string;
  accessKey: string;
  resourceId: string;
  // volcUrls and wsUrls are the engine's addresses, in order; blank
  // entries are dropped on saving.
  volcUrls: string[];
  wsUrls: string[];
  token: string;
  clearToken: boolean;
};

export function engineOf(voice: Voice | undefined): VoiceEngine {
  if (voice?.kind === VoiceEngineKind.VOLC) return "volc";
  if (voice?.kind === VoiceEngineKind.WS) return "ws";
  return "off";
}

// formOf is the form for the setting as the Node holds it.
export function formOf(voice: Voice | undefined): VoiceForm {
  return {
    engine: engineOf(voice),
    signIn: voice?.volc?.appKey ? "access" : "key",
    apiKey: "",
    appKey: voice?.volc?.appKey ?? "",
    accessKey: "",
    resourceId: voice?.volc?.resourceId ?? "",
    volcUrls: voice?.volc?.urls ?? [],
    wsUrls: voice?.ws?.urls ?? [],
    token: "",
    clearToken: false,
  };
}

// Saving is what Save does: turn voice off, set it, or nothing, with the
// field that keeps it from being saved.
export type Saving =
  | { kind: "remove" }
  | { kind: "save"; voice: VoiceSetting }
  | { kind: "none"; missing?: "apiKey" | "appKey" | "accessKey" | "wsUrl" | "volcUrl" };

const wsUrl = /^wss?:\/\/[^\s/]+/i;

// urlsOf is the addresses to save, or undefined if one is not a WebSocket
// URL.
function urlsOf(entries: string[]): string[] | undefined {
  const urls = [...new Set(entries.map((u) => u.trim()).filter(Boolean))];
  return urls.every((u) => wsUrl.test(u)) ? urls : undefined;
}

// savingOf is what saving form does, given the setting held.
export function savingOf(form: VoiceForm, held: Voice | undefined): Saving {
  const was = engineOf(held);
  if (form.engine === "off") return was === "off" ? { kind: "none" } : { kind: "remove" };
  if (form.engine === "volc") {
    // A held secret is kept only for the same way of signing in.
    const kept = was === "volc" && formOf(held).signIn === form.signIn && !!held?.volc?.keyHint;
    const urls = urlsOf(form.volcUrls);
    if (!urls) return { kind: "none", missing: "volcUrl" };
    const volc = { resourceId: form.resourceId.trim(), urls };
    if (form.signIn === "key") {
      const apiKey = form.apiKey.trim();
      if (!apiKey && !kept) return { kind: "none", missing: "apiKey" };
      return {
        kind: "save",
        voice: { kind: VoiceEngineKind.VOLC, volc: { ...volc, apiKey, appKey: "", accessKey: "" } },
      };
    }
    const appKey = form.appKey.trim();
    const accessKey = form.accessKey.trim();
    if (!appKey) return { kind: "none", missing: "appKey" };
    if (!accessKey && !kept) return { kind: "none", missing: "accessKey" };
    return {
      kind: "save",
      voice: { kind: VoiceEngineKind.VOLC, volc: { ...volc, apiKey: "", appKey, accessKey } },
    };
  }
  const urls = urlsOf(form.wsUrls);
  if (!urls?.length) return { kind: "none", missing: "wsUrl" };
  const token = form.token.trim();
  return {
    kind: "save",
    voice: {
      kind: VoiceEngineKind.WS,
      ws: { urls, token, clearToken: form.clearToken && !token },
    },
  };
}
