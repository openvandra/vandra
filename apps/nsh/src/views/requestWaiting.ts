import type { Request } from "@vandra/app";
import { sharedText } from "./messages.ts";

export function currentRequest(requests: readonly Request[]): Request | undefined {
  const unanswered = requests.filter((request) => !request.answer);
  return unanswered.find((request) => request.kind.case === "permission") ?? unanswered[0];
}

export function requestSummary(request: Request): string {
  const kind = request.kind;
  if (kind.case === "permission")
    return `${sharedText("request.permission").replace("{tool}", kind.value.tool)} ${kind.value.title}`.trim();
  if (kind.case === "start")
    return sharedText("request.start").replace("{title}", kind.value.choice?.title ?? "");
  if (kind.case === "questions")
    return kind.value.questions.length > 1
      ? sharedText("request.questions").replace("{n}", String(kind.value.questions.length))
      : sharedText("request.question");
  return sharedText("request.unknown");
}
