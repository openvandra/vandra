// The lookup belongs to the original command. A new check immediately
// invalidates any previously displayed permission to retry.
export type RecoveryState = {
  lookup?: "checking" | "pending" | "failed" | "missing";
};

export type WriteRecovery = {
  action: string;
  status: NonNullable<RecoveryState["lookup"]> | "unchecked" | "no-id";
  check(): Promise<unknown>;
  retry(): Promise<unknown>;
  abandon(): boolean;
};

export function writeRecovery(
  entry: RecoveryState & { id?: Uint8Array },
  action: string,
  current: () => boolean,
  check: () => Promise<unknown>,
  release: (retrying: boolean) => void,
  retry: () => Promise<unknown>,
): WriteRecovery {
  const id = entry.id;
  const status = id?.length ? (entry.lookup ?? "unchecked") : "no-id";
  const ready = () =>
    current() &&
    id === entry.id &&
    (status === "no-id" || (status === "missing" && entry.lookup === "missing"));
  return {
    action,
    status,
    async check() {
      if (!current() || id !== entry.id) throw new Error("Check the current Node first.");
      return check();
    },
    async retry() {
      if (!ready()) throw new Error("Check the previous request first.");
      // Consume the choice and reserve the original slot in the same turn.
      release(true);
      return retry();
    },
    abandon() {
      if (!ready()) return false;
      release(false);
      return true;
    },
  };
}
