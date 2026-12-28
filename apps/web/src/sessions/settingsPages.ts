export const settingsSubpages = [
  "voice",
  "exits",
  "speech-recognition",
  "agent-sessions",
  "mcp-servers",
  "routing",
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
  "mcp-servers": "mcpServers.title",
  routing: "settings.routing",
  "access-tokens": "tokens.title",
  updates: "update.title",
} as const;
