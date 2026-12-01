export const settingsSubpages = [
  "voice",
  "speech-recognition",
  "agent-sessions",
  "updates",
] as const;
export type SettingsSubpage = (typeof settingsSubpages)[number];
export type SettingsPageId = "general" | SettingsSubpage;

export const settingsLabels = {
  general: "settings.general",
  voice: "voice.title",
  "speech-recognition": "settings.speechRecognition",
  "agent-sessions": "settings.agentSessionDefaults",
  updates: "appUpdate.title",
} as const;

export function settingsPageOf(
  page: SettingsSubpage | undefined,
  hasUpdates: boolean,
): SettingsPageId {
  return page && (page !== "updates" || hasUpdates) ? page : "general";
}
