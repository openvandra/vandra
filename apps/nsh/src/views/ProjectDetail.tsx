import type { AppProject } from "agentui/native";

export function projectDetail(branch?: string, activity?: string): Pick<AppProject, "detail"> {
  return { detail: [branch, activity].filter(Boolean).join(" · ") || undefined };
}
