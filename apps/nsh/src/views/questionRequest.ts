import type { Request } from "@vandra/app";

export function canAnswerQuestions(
  request: Request,
  state: {
    connected: boolean;
    available: boolean;
    pending: boolean;
    accepted: boolean;
    uncertain: boolean;
  },
): boolean {
  return (
    state.connected &&
    state.available &&
    !state.pending &&
    !state.accepted &&
    !state.uncertain &&
    !request.answer &&
    request.kind.case === "questions"
  );
}
