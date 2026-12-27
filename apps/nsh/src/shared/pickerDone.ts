import type { ModelChoice } from "../../../web/src/sessions/modelChoice.ts";

// Said is a choice the picker says: the agent a conversation runs on and
// its model.
export interface Said {
  agent: string;
  choice: ModelChoice;
}

// Done compares a touch draft with the choice supplied to the picker.
// A session update while it is open must not turn the original model
// or effort into a new selection.
export function touchSessionBase(previous: Said | undefined, editing: Said | undefined) {
  if (!editing) return;
  return previous?.agent === editing.agent ? previous : editing;
}

// Told is what one gesture said, in any order: a touch page's Done says
// the agent, the model and the thinking at once.
export interface Told {
  agent?: string;
  pick?: Said;
  effort?: string;
}

// An existing session can send just the slider change. Replaying the
// mirrored model here would undo a pick the Node has yet to publish.
export function effortOnly(told: Told): Pick<ModelChoice, "effort"> | undefined {
  if (told.pick || told.agent !== undefined || told.effort === undefined) return undefined;
  return { effort: told.effort };
}

// settle makes what was told one choice over now: a model picked, else
// another agent's fresh choice, else now's; with the thinking told, as keep
// keeps it for that model. Only another agent told is that alone.
export function settle(
  now: Said,
  told: Told,
  fresh: ModelChoice,
  keep: (said: Said, effort: string) => string,
): { said: Said } | { agent: string } | undefined {
  const agent = told.pick?.agent ?? told.agent ?? now.agent;
  const base =
    told.pick ??
    (agent !== now.agent ? { agent, choice: fresh } : told.effort !== undefined ? now : undefined);
  if (!base) return undefined;
  if (told.effort === undefined) return told.pick ? { said: base } : { agent };
  return {
    said: { agent: base.agent, choice: { ...base.choice, effort: keep(base, told.effort) } },
  };
}
