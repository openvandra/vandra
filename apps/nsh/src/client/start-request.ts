import type { Request, StartChoice } from "@vandra/app";

export function startAnswer(requests: readonly Request[], id: string, choice: StartChoice | null) {
  const request = requests.find((request) => request.id === id);
  if (!request || request.answer || request.kind.case !== "start")
    throw new Error("This session-start request has changed. Review it again.");
  if (choice === null) return null;
  if (!request.kind.value.choice) throw new Error("The Node has not proposed a session yet.");
  const limits = {
    node: 128,
    agent: 128,
    provider: 128,
    model: 1024,
    effort: 128,
    permission: 128,
    cwd: 4096,
    title: 1024,
    prompt: 64 * 1024,
  } as const;
  for (const [field, limit] of Object.entries(limits)) {
    const value = choice[field as keyof typeof limits];
    if (
      typeof value !== "string" ||
      new TextEncoder().encode(value).length > limit ||
      value.includes("\0")
    )
      throw new Error("The proposed session contains an invalid field.");
  }
  if (!choice.agent || typeof choice.child !== "boolean")
    throw new Error("Review the proposed agent.");
  return {
    ...choice,
    prompt:
      !choice.prompt.trim() || choice.prompt === request.kind.value.prompt ? "" : choice.prompt,
  };
}
