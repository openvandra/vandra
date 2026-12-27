import type { CommandOutcome } from "@openvandra/keywire/state";

// LatestGuard drops stale async completions so an older parameter update
// cannot overwrite or clear the UI status of a newer choice or another session.
export class LatestGuard {
  private seq = 0;

  next(): number {
    this.seq += 1;
    return this.seq;
  }

  isCurrent(seq: number): boolean {
    return seq === this.seq;
  }

  reset(): void {
    this.seq += 1;
  }
}

// AccountSwitchGuard tracks an in-flight local-account switch with its own
// independent sequence id so concurrent model, effort, or custom-model
// submissions are blocked during the switch and cleanup never leaks across
// unrelated LatestGuard ticks or session transitions.
export class AccountSwitchGuard {
  private seq = 0;
  private activeId: number | undefined;
  private activeLabel: string | undefined;

  get switching(): boolean {
    return this.activeId !== undefined;
  }

  get label(): string | undefined {
    return this.activeLabel;
  }

  begin(label: string): number | undefined {
    if (this.activeId !== undefined) return undefined;
    this.seq += 1;
    this.activeId = this.seq;
    this.activeLabel = label;
    return this.activeId;
  }

  finish(id: number): boolean {
    if (this.activeId !== id) return false;
    this.activeId = undefined;
    this.activeLabel = undefined;
    return true;
  }

  reset(): void {
    this.seq += 1;
    this.activeId = undefined;
    this.activeLabel = undefined;
  }
}

export type PermissionSend = (level: string, revision: bigint) => Promise<CommandOutcome>;

export type PermissionResult =
  | { accepted: true; level: string }
  | { accepted: false; level: string; message: string; conflict: boolean; transportError: boolean };

interface PendingPermission {
  level: string;
  baseRevision: bigint;
  send: PermissionSend;
  onResult: (result: PermissionResult) => void;
}

// PermissionQueue serializes permission changes for a single session,
// coalescing rapid clicks (A -> B -> C becomes A then C) while binding each
// queued click to its click-time revision and advancing strictly along this
// queue's own confirmed revisions. External revision advances, rejections, or
// uncertain transport errors halt the queue and reject stale clicks fail-closed
// so a lagging click can never overwrite another actor's change.
export class PermissionQueue {
  private generation = 0;
  private inFlight = false;
  private pending: PendingPermission | undefined;
  private mirrorRevision: bigint;
  // externalFloor is the highest revision observed that is not explained by
  // this queue's own contiguous chain of accepted changes. Any click whose
  // baseRevision is below externalFloor is rejected fail-closed.
  private externalFloor: bigint;
  private ownChainStart: bigint | undefined;
  private ownChainEnd: bigint | undefined;
  private activeSentRevision: bigint | undefined;

  constructor(initialRevision: bigint) {
    this.mirrorRevision = initialRevision;
    this.externalFloor = initialRevision;
  }

  private ownCeiling(): bigint {
    if (this.activeSentRevision !== undefined) {
      return this.activeSentRevision + 1n;
    }
    return this.ownChainEnd ?? this.externalFloor;
  }

  // sync observes the latest mirrored permissionRevision from the Node without
  // downgrading on lagging mirrors. Any advance beyond our own confirmed or
  // in-flight revision establishes a new externalFloor and breaks our chain.
  sync(mirrorRevision: bigint): void {
    if (mirrorRevision <= this.mirrorRevision) return;
    this.mirrorRevision = mirrorRevision;
    if (mirrorRevision > this.ownCeiling()) {
      this.externalFloor = mirrorRevision;
      this.ownChainStart = undefined;
      this.ownChainEnd = undefined;
    }
  }

  // reset invalidates any in-flight or queued updates and binds to a new session.
  reset(mirrorRevision: bigint): void {
    this.generation += 1;
    this.inFlight = false;
    this.pending = undefined;
    this.mirrorRevision = mirrorRevision;
    this.externalFloor = mirrorRevision;
    this.ownChainStart = undefined;
    this.ownChainEnd = undefined;
    this.activeSentRevision = undefined;
  }

  // invalidate drops any in-flight completion or queued update on unmount.
  invalidate(): void {
    this.generation += 1;
    this.inFlight = false;
    this.pending = undefined;
    this.activeSentRevision = undefined;
  }

  private isCoveredByOwnChain(baseRevision: bigint): boolean {
    return (
      this.ownChainStart !== undefined &&
      this.ownChainEnd !== undefined &&
      baseRevision >= this.ownChainStart &&
      baseRevision <= this.ownChainEnd &&
      this.mirrorRevision <= this.ownChainEnd
    );
  }

  submit(
    level: string,
    mirrorRevision: bigint,
    send: PermissionSend,
    onResult: (result: PermissionResult) => void,
  ): Promise<void> {
    this.sync(mirrorRevision);
    if (mirrorRevision < this.externalFloor) {
      onResult({
        accepted: false,
        level,
        message: "",
        conflict: true,
        transportError: false,
      });
      return Promise.resolve();
    }
    const item: PendingPermission = { level, baseRevision: mirrorRevision, send, onResult };
    if (this.inFlight) {
      this.pending = item;
      return Promise.resolve();
    }
    const nextRevision =
      this.ownChainEnd !== undefined && this.ownChainEnd >= this.externalFloor
        ? this.ownChainEnd
        : this.externalFloor;
    if (mirrorRevision !== nextRevision && !this.isCoveredByOwnChain(mirrorRevision)) {
      onResult({
        accepted: false,
        level,
        message: "",
        conflict: true,
        transportError: false,
      });
      return Promise.resolve();
    }
    return this.drain(item, nextRevision);
  }

  private takePending(): PendingPermission | undefined {
    const next = this.pending;
    this.pending = undefined;
    return next;
  }

  private async drain(initial: PendingPermission, startRevision: bigint): Promise<void> {
    const gen = this.generation;
    this.inFlight = true;
    let chainRevision = startRevision;
    let current: PendingPermission | undefined = initial;
    try {
      while (current !== undefined && gen === this.generation) {
        const item = current;
        this.pending = undefined;
        const sentRevision = chainRevision;
        this.activeSentRevision = sentRevision;
        let outcome:
          | { ok: true }
          | { ok: false; message: string; conflict: boolean; transportError: boolean };
        try {
          const out = await item.send(item.level, sentRevision);
          if (gen !== this.generation) return;
          if (out.accepted) {
            outcome = { ok: true };
          } else {
            outcome = {
              ok: false,
              message: out.message,
              conflict: out.code === "stale",
              transportError: false,
            };
          }
        } catch (error) {
          if (gen !== this.generation) return;
          outcome = {
            ok: false,
            message: error instanceof Error ? error.message : String(error),
            conflict: false,
            transportError: true,
          };
        }

        if (!outcome.ok) {
          this.activeSentRevision = undefined;
          this.ownChainStart = undefined;
          this.ownChainEnd = undefined;
          if (outcome.conflict) {
            const minExternal = sentRevision + 1n;
            if (minExternal > this.externalFloor) this.externalFloor = minExternal;
            if (minExternal > this.mirrorRevision) this.mirrorRevision = minExternal;
          } else if (this.mirrorRevision > this.externalFloor) {
            this.externalFloor = this.mirrorRevision;
          }
          // Stop draining on any rejection or uncertain transport error so
          // queued clicks never silently overwrite a concurrent change.
          const latest = this.takePending() ?? item;
          latest.onResult({
            accepted: false,
            level: latest.level,
            message: outcome.message,
            conflict: outcome.conflict,
            transportError: outcome.transportError,
          });
          return;
        }

        const nextRevision = sentRevision + 1n;
        this.activeSentRevision = undefined;
        // If another actor already advanced permissionRevision past our own
        // confirmed revision before this late accept arrived, do not rebuild an
        // obsolete chain and notify the latest intent of the conflict.
        if (this.externalFloor > nextRevision || this.mirrorRevision > nextRevision) {
          this.ownChainStart = undefined;
          this.ownChainEnd = undefined;
          if (this.mirrorRevision > this.externalFloor) {
            this.externalFloor = this.mirrorRevision;
          }
          const latest = this.takePending() ?? item;
          latest.onResult({
            accepted: false,
            level: latest.level,
            message: "",
            conflict: true,
            transportError: false,
          });
          return;
        }
        if (this.ownChainStart === undefined) {
          this.ownChainStart = sentRevision;
        }
        this.ownChainEnd = nextRevision;
        chainRevision = nextRevision;

        const queued = this.takePending();
        if (queued === undefined) {
          item.onResult({ accepted: true, level: item.level });
          return;
        }
        // If the queued click's base revision is out of range for our confirmed
        // chain, stop and ask the user to choose again instead of overwriting.
        if (queued.baseRevision > nextRevision || queued.baseRevision < this.externalFloor) {
          queued.onResult({
            accepted: false,
            level: queued.level,
            message: "",
            conflict: true,
            transportError: false,
          });
          return;
        }
        current = queued;
      }
    } finally {
      if (gen === this.generation) {
        this.inFlight = false;
        this.activeSentRevision = undefined;
      }
    }
  }
}
