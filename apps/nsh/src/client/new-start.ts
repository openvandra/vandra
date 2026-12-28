import { signal } from "nsh";
import type { DraftChoices } from "../shared/draftChoices.ts";
import type { WorktreeAttempt } from "./worktrees.ts";

// NEW_DRAFT is the box of the one message written for a new conversation,
// wherever it is then started.
export const NEW_DRAFT = "new";

// Checkout is where in a project a conversation starts: its own checkout, or a
// new worktree. fresh is absent until the user says which.
export type Checkout = {
  node: string;
  project: string;
  fresh?: boolean;
  branch: string;
  from: string;
};
// Created is a conversation made for a message, at a place and in a directory
// of a Node; worktree names the attempt that made the directory for it.
export type Created = {
  place: string;
  id: string;
  node: string;
  path: string;
  worktree?: string;
  agent?: string;
  provider?: string;
  model?: string;
};

export type DraftTarget = Pick<DraftChoices, "agent" | "provider" | "model">;

/** Whether an existing prepared session still matches the draft's target. */
export function sessionMatchesDraft(session: DraftTarget, draft: DraftTarget): boolean {
  return (
    session.agent === draft.agent &&
    session.provider === draft.provider &&
    session.model === draft.model
  );
}

/**
 * Binds the composer's displayed choice to a prepared session's actual target
 * so the picker never shows another account while retrying the first message.
 */
export function boundDraftChoices(
  choices: DraftChoices,
  made: Created | undefined,
  listed?: DraftTarget,
): DraftChoices {
  if (!made) return choices;
  const target = listed ?? (made.agent !== undefined ? made : undefined);
  if (!target?.agent) return choices;
  return {
    ...choices,
    agent: target.agent,
    provider: target.provider ?? "",
    model: target.model ?? "",
  };
}
const MAX_CHOICES = 8;
const MAX_STARTS = 16;

// worktreeKey names the attempt for a new worktree chosen at checkout.
export const worktreeKey = ({ node, project, branch, from }: Checkout) =>
  JSON.stringify([node, project, branch, from]);

// placeOf names where a message starts: target is what else the page lets the
// user choose there.
export const placeOf = (node: string, project = "", target = "") =>
  JSON.stringify([node, project, target]);

// NewStart is what was chosen and already made for a message that has not gone
// out: kept as long as its draft, the page that shows it coming and going.
export class NewStart {
  // One send at a time, whichever page began it.
  readonly sending = signal(false);
  // switching is while the machine it starts on is being changed.
  readonly switching = signal(false);
  readonly choices = signal<readonly Checkout[]>([]);
  readonly created = signal<readonly Created[]>([]);
  // The conversation whose creation has no known outcome yet.
  pending?: Created;
  // The project last chosen on each machine, for coming back to it.
  readonly projects = new Map<string, string>();
  // The draft agent/account/model choices last picked on each machine.
  readonly #draftPicks = signal<ReadonlyMap<string, Partial<DraftChoices>>>(new Map());
  readonly #attempts = new Map<string, WorktreeAttempt>();
  readonly #dropped = signal(0);

  picked(node: string): Partial<DraftChoices> {
    return this.#draftPicks().get(node) ?? {};
  }
  pick(node: string, choices: Partial<DraftChoices>) {
    const next = new Map(this.#draftPicks());
    next.delete(node);
    if (Object.keys(choices).length > 0) {
      next.set(node, choices);
      while (next.size > MAX_CHOICES) {
        const oldest = next.keys().next().value;
        if (oldest !== undefined) next.delete(oldest);
      }
    }
    this.#draftPicks.set(next);
  }

  // attempt is the worktree for target, named once: what was asked for before
  // is found again under its name.
  attempt(target: string, name: () => string): WorktreeAttempt {
    this.#dropped();
    let attempt = this.#attempts.get(target);
    if (attempt) return attempt;
    attempt = { branch: name() };
    if (this.#attempts.size >= MAX_CHOICES) {
      const rows = [...this.#attempts];
      // One never asked for made nothing.
      this.#attempts.delete((rows.find(([, old]) => !old.before) ?? rows[0])[0]);
    }
    this.#attempts.set(target, attempt);
    return attempt;
  }
  choose(next: Checkout) {
    const others = this.choices().filter(
      (entry) => entry.node !== next.node || entry.project !== next.project,
    );
    this.choices.set([...others, next].slice(-MAX_CHOICES));
  }
  // A history folder can be a symlink. A worktree and its conversation
  // move together, and a creation already at the real path wins.
  resolveProject(node: string, path: string, project: string) {
    const choice = this.choices().find((entry) => entry.node === node && entry.project === path);
    if (choice) {
      this.choices.set(this.choices().filter((entry) => entry !== choice));
      this.choose({ ...choice, project });
    }
    // placeOf and worktreeKey both start with the Node and project.
    const resolve = (key: string) => {
      const [machine, folder, ...rest] = JSON.parse(key) as string[];
      return machine === node && folder === path ? JSON.stringify([node, project, ...rest]) : key;
    };
    const occupied = new Set(this.created().map((entry) => entry.worktree ?? entry.place));
    for (const [key, attempt] of this.#attempts) {
      if (attempt.before) occupied.add(key);
    }
    for (const [key, attempt] of [...this.#attempts]) {
      const next = resolve(key);
      if (next === key) continue;
      this.#attempts.delete(key);
      if (!occupied.has(next)) this.#attempts.set(next, attempt);
    }
    const move = (entry: Created) => {
      const place = resolve(entry.place);
      if (place === entry.place) return entry;
      const worktree = entry.worktree && resolve(entry.worktree);
      if (occupied.has(worktree ?? place)) return undefined;
      return worktree ? { ...entry, place, worktree } : { ...entry, place };
    };
    for (const entry of this.created()) {
      const next = move(entry);
      if (next === entry) continue;
      this.created.set(this.created().filter((old) => old !== entry));
      if (next) this.keep(next);
    }
    if (this.pending) this.pending = move(this.pending);
  }
  // made is the conversation there already is for the message at place.
  made(place: string) {
    return this.created().find((entry) => entry.place === place);
  }
  // A conversation never changes directory, so what was asked for is enough:
  // the cwd its Node tells can be another name of the same folder.
  matches(made: Created, worktree: string | undefined) {
    if (made.worktree !== worktree) return false;
    return !worktree || this.#attempts.get(worktree)?.path === made.path;
  }
  keep(made: Created) {
    const others = this.created().filter((entry) => entry.place !== made.place);
    this.created.set([...others, made].slice(-MAX_CHOICES));
  }
  // forget lets go of a worktree and of the conversations in it.
  forget(target: string) {
    this.#attempts.delete(target);
    this.created.set(this.created().filter((entry) => entry.worktree !== target));
    this.#dropped.set(this.#dropped() + 1);
  }
  // leave lets go of a conversation that is no longer this message's, and of
  // its worktree. A name the user gave that is spent: the next has its own.
  leave(made: Created) {
    this.created.set(this.created().filter((entry) => entry.id !== made.id));
    if (made.worktree) this.#leaveWorktree(made.worktree);
  }
  #leaveWorktree(target: string) {
    this.forget(target);
    this.choices.set(
      this.choices().map((entry) =>
        worktreeKey(entry) === target ? { ...entry, branch: "" } : entry,
      ),
    );
  }
  // asked says whether a worktree was asked for.
  asked() {
    return [...this.#attempts.values()].some((attempt) => attempt.before);
  }
  // abandon is for a message that was given up: what was made for it is not for
  // the next one, which still starts where the user chose.
  abandon() {
    for (const made of this.created()) this.leave(made);
    for (const [target, attempt] of [...this.#attempts])
      if (attempt.before) this.#leaveWorktree(target);
    this.pending = undefined;
  }
  // reset is for a message that went out.
  reset() {
    this.choices.set([]);
    this.created.set([]);
    this.pending = undefined;
    this.projects.clear();
    this.#draftPicks.set(new Map());
    this.#attempts.clear();
  }
}

export class NewStarts {
  #starts = new Map<string, NewStart>();
  of(network: string, box: string): NewStart {
    const draft = `${network}/${box}`;
    const start = this.#starts.get(draft) ?? new NewStart();
    this.#starts.delete(draft);
    this.#starts.set(draft, start);
    for (const [key, old] of this.#starts)
      if (this.#starts.size > MAX_STARTS && old !== start && !old.sending())
        this.#starts.delete(key);
    return start;
  }
  clear() {
    this.#starts.clear();
  }
}
