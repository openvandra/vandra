// Antigravity keeps asking by the level its turn began in: a level that
// edits without asking, chosen while it works, has Vandra allow its edits,
// but its commands follow the new level only from the next message.
export const commandsWaitForNextMessage = (agent: string, level: string, running: boolean) =>
  running && agent === "agy-acp" && (level === "accept-edits" || level === "auto");
