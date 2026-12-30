const word = (w: string) => w.charAt(0).toUpperCase() + w.slice(1);

// modelLabel names a model as its maker does, from the id an agent
// records: "claude-opus-5-5-20261001" is "Opus 5.5", "gpt-5.3-codex"
// "GPT-5.3 Codex". Another keeps its id.
export function modelLabel(id: string): string {
  const claude = /^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?$/.exec(id);
  if (claude) return `${word(claude[1]!)} ${claude[2]}${claude[3] ? `.${claude[3]}` : ""}`;
  const gpt = /^gpt-(\d+(?:\.\d+)?)((?:-[a-z0-9]+)*)$/.exec(id);
  if (gpt) {
    const rest = gpt[2]!.split("-").filter(Boolean).map(word);
    return [`GPT-${gpt[1]}`, ...rest].join(" ");
  }
  return id;
}
