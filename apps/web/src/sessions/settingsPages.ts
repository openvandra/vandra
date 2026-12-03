export const settingsSubpages = [
  "voice",
  "exits",
  "speech-recognition",
  "agent-sessions",
  "routing",
  "updates",
] as const;
export type SettingsSubpage = (typeof settingsSubpages)[number];
export type SettingsPageId = "general" | SettingsSubpage;

export const settingsLabels = {
  general: "settings.general",
  exits: "exits.title",
  voice: "voice.title",
  "speech-recognition": "settings.speechRecognition",
  "agent-sessions": "settings.agentSessionDefaults",
  routing: "settings.routing",
  updates: "appUpdate.title",
} as const;

export function settingsPageOf(
  page: SettingsSubpage | undefined,
  hasUpdates: boolean,
): SettingsPageId {
  return page && (page !== "updates" || hasUpdates) ? page : "general";
}
