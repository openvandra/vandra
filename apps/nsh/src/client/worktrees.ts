import { Failure, type Remote } from "@openvandra/keywire/state";
import {
  addWorktree,
  ChangeScope,
  type Changes,
  type Checkout,
  listChanges,
  listWorktrees,
  type Worktrees,
} from "@vandra/app";
import { accessLost } from "./settings-mirrors.ts";
import { commandWithin, READ_TIMEOUT_MS, readWithin, withSignal } from "./timeout.ts";

export type ProjectCheckouts = {
  path: string;
  // read is whether the Node has answered for path.
  read: boolean;
  checkouts: Checkout[];
  // branches are what a new worktree can start from, main first.
  branches: string[];
  main: string;
  partial: boolean;
  error: string;
};

// The project can be a subdirectory of a linked checkout nested in another.
export function containingCheckout(path: string, checkouts: readonly Checkout[]) {
  const directory = (value: string) => `${value.replaceAll("\\", "/").replace(/\/+$/, "")}/`;
  const project = directory(path);
  let match: Checkout | undefined;
  let length = 0;
  for (const entry of checkouts) {
    const root = directory(entry.path);
    if (entry.path && root.length > length && project.startsWith(root)) {
      match = entry;
      length = root.length;
    }
  }
  return match;
}

const none = (path: string, error = ""): ProjectCheckouts => ({
  path,
  read: false,
  checkouts: [],
  branches: [],
  main: "",
  partial: false,
  error,
});

// WorktreeAttempt is one worktree asked for. Its answer can be lost though the
// Node made the worktree: so it is named before it is asked for, and looked
// for by that name.
export type WorktreeAttempt = {
  branch: string;
  // What was there before the first asking.
  before?: { paths: string[]; partial: boolean };
  path?: string;
  // unproven is a worktree found rather than answered: the Node stops git when
  // the link is lost, which can leave some of its files out.
  unproven?: boolean;
};

// BranchTaken is a name that cannot be used, whoever has it.
export class BranchTaken extends Error {}

const hasBranch = (list: Worktrees, branch: string) =>
  list.branches.includes(branch) || list.checkouts.some((entry) => entry.branch === branch);

// WorktreeClient reads the checkouts of the project a new conversation starts
// in, and makes the one it asks for.
export class WorktreeClient {
  snapshot = none("");
  #remote?: Remote;
  #node = "";
  #asked = 0;
  #refreshAbort?: AbortController;
  #listeners = new Set<(value: ProjectCheckouts) => void>();

  watch(listener: (value: ProjectCheckouts) => void) {
    this.#listeners.add(listener);
    listener(this.snapshot);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  // attach reads the checkouts again; those of the same Node stay in sight
  // meanwhile, and while it is out of reach. Switching to another Node clears
  // the previous Node's path and checkouts instead of querying the new Node.
  attach(remote?: Remote, node = "") {
    this.#refreshAbort?.abort();
    this.#remote = remote;
    if (remote && node !== this.#node) {
      const switched = this.#node !== "";
      this.#node = node;
      this.#asked++;
      // A project picked before the first connection is still to be read.
      this.#set(none(switched ? "" : this.snapshot.path));
      if (switched) return;
    }
    void this.refresh();
  }

  clear() {
    this.#refreshAbort?.abort();
    this.#asked++;
    this.#node = "";
    this.#remote = undefined;
    this.#set(none(""));
  }

  select(path: string): Promise<void> {
    if (path !== this.snapshot.path) this.#set(none(path));
    return this.refresh();
  }

  // An answer for what was selected before is let go.
  async refresh(): Promise<void> {
    const asked = ++this.#asked;
    this.#refreshAbort?.abort();
    const ac = new AbortController();
    this.#refreshAbort = ac;
    const remote = this.#remote;
    const { path } = this.snapshot;
    if (!path || !remote) return;
    let next: ProjectCheckouts;
    try {
      const { checkouts, branches, main, partial } = await readWithin(
        (sig) => listWorktrees(withSignal(remote, sig), path),
        { ms: READ_TIMEOUT_MS, signal: ac.signal },
      );
      const here = checkouts.filter((entry) => !entry.gone);
      const bases = [main, ...here.map((entry) => entry.branch), ...branches].filter(Boolean);
      next = {
        path,
        read: true,
        checkouts: here,
        branches: [...new Set(bases)],
        main,
        partial,
        error: "",
      };
    } catch (cause) {
      if (ac.signal.aborted && asked !== this.#asked) return;
      next = accessLost(cause)
        ? none(path, String(cause))
        : { ...this.snapshot, error: String(cause) };
    } finally {
      if (this.#refreshAbort === ac) this.#refreshAbort = undefined;
    }
    if (asked === this.#asked) this.#set(next);
  }

  // make asks for the attempt's worktree, or takes up the one an earlier asking
  // made. Creating a worktree in a large repo can be slow, so addWorktree is
  // allowed a longer deadline and can be stopped separately.
  async make(
    path: string,
    attempt: WorktreeAttempt,
    from: string,
    named: boolean,
    signal?: AbortSignal,
  ) {
    if (attempt.path) return attempt.path;
    const remote = this.#remote;
    if (!remote) throw new Error("Connect to the Node first.");
    const { branch } = attempt;
    const found = (list: Worktrees) => {
      const { paths, partial } = attempt.before!;
      const made = list.checkouts.find(
        (entry) => entry.branch === branch && !entry.gone && !paths.includes(entry.path),
      );
      if (made && !(named && partial)) {
        attempt.unproven = true;
        attempt.path = made.path;
        return made.path;
      }
      if (!made && list.partial)
        throw new Error(
          `The checkout list is incomplete. Send again to look for the worktree ${branch}.`,
        );
      if (made || hasBranch(list, branch))
        throw new BranchTaken(
          `The branch ${branch} is there now${made ? `, in ${made.path}` : ""}, but not surely from this message. Choose another name or checkout.`,
        );
    };
    const list = await readWithin((sig) => listWorktrees(withSignal(remote, sig), path), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
    if (attempt.before) {
      const made = found(list);
      if (made) return made;
    } else if (hasBranch(list, branch))
      throw new BranchTaken(`The branch ${branch} already exists. Choose another name.`);
    attempt.before = {
      paths: list.checkouts.map((entry) => entry.path),
      partial: list.partial,
    };
    try {
      attempt.path = (
        await commandWithin(
          (sig) => addWorktree(withSignal(remote, sig), path, branch, from ? { from } : {}),
          {
            remote,
            ms: 120_000,
            signal,
            message:
              "Worktree creation was not confirmed. Check the worktrees before trying again.",
          },
        )
      ).path;
      return attempt.path;
    } catch (cause) {
      let now: Worktrees;
      try {
        now = await readWithin((sig) => listWorktrees(withSignal(remote, sig), path), {
          ms: READ_TIMEOUT_MS,
          signal,
        });
      } catch {
        throw new Error(
          `The Node did not say whether it made the worktree ${branch}. Send again to look for it.`,
        );
      }
      const made = found(now);
      if (made) return made;
      throw cause;
    }
  }

  // whole says whether session's worktree has all its files: it was just made,
  // so nothing in it differs from its branch. "unread" is one git cannot read:
  // it writes what it checked out only at the end, and may still be at it.
  async whole(session: string, signal?: AbortSignal): Promise<boolean | "unread"> {
    const remote = this.#remote;
    if (!remote) throw new Error("Connect to the Node first.");
    let changes: Changes;
    try {
      changes = await readWithin(
        (sig) => listChanges(withSignal(remote, sig), session, ChangeScope.UNCOMMITTED),
        { ms: READ_TIMEOUT_MS, signal },
      );
    } catch (cause) {
      if (cause instanceof Failure && cause.code !== "unreachable") return "unread";
      throw cause;
    }
    return changes.repository && !changes.partial && !changes.files.length;
  }

  #set(value: ProjectCheckouts) {
    this.snapshot = value;
    for (const listener of this.#listeners) listener(value);
  }
}
