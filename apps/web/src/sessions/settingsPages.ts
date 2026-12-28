export const settingsSubpages = [
  "voice",
  "exits",
  "speech-recognition",
  "agent-sessions",
  "routing",
  "skills",
  "access-tokens",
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
  skills: "skills.title",
  "access-tokens": "tokens.title",
  updates: "update.title",
} as const;
