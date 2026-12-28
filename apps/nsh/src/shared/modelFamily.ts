// Words of a family's slug written other than capitalised.
const spelled: Record<string, string> = {
  ai: "AI",
  deepseek: "DeepSeek",
  glm: "GLM",
  gpt: "GPT",
  llm: "LLM",
  minimax: "MiniMax",
  oss: "OSS",
  vl: "VL",
};

// familyHeading names a model family by its slug, as models.dev gives it:
// "claude-opus" is "Claude Opus", "gpt-codex" is "GPT Codex".
export function familyHeading(family: string): string {
  return family
    .split(/[-_\s]+/)
    .filter(Boolean)
    .map((word) => spelled[word.toLowerCase()] ?? word.charAt(0).toUpperCase() + word.slice(1))
    .join(" ");
}
