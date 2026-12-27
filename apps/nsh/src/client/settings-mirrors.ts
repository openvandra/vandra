import { Failure, type Mirror, type Remote } from "@openvandra/keywire/state";

export function nodeAccessLost(error: unknown) {
  return error instanceof Failure && (error.code === "unauthorized" || error.code === "revoked");
}

// A refusal applies to the resource that was read. It can be the only
// collection the device is not allowed to see.
function resourceDenied(error: unknown) {
  return (
    error instanceof Failure && ["forbidden", "denied", "permission_denied"].includes(error.code)
  );
}

export function accessLost(error: unknown) {
  return nodeAccessLost(error) || resourceDenied(error);
}

// Undefined clears just this collection after access to it was denied.
type Publish = (mirror: Mirror | undefined) => void;

// Page-scoped mirrors replace the previous snapshot only after a complete
// sync. An empty synced collection is authoritative, an empty reset is not.
// Keywire can terminate a stream with mirror.error without an onChange.
export class SettingsMirrors {
  #open = new Map<Mirror, Publish>();
  #timer?: ReturnType<typeof setInterval>;
  #syncing = false;
  constructor(
    private state: (syncing: boolean) => void,
    private failed: (error: Error) => void,
  ) {}
  watch(remote: Remote, collection: string, publish: Publish) {
    let first = false;
    let mirror: Mirror | undefined;
    const change = () => {
      if (!mirror) {
        first = true;
        return;
      }
      if (!this.#open.has(mirror)) return;
      if (!mirror.error && mirror.synced !== false) publish(mirror);
      this.#check();
    };
    mirror = remote.mirror(collection, change);
    this.#open.set(mirror, publish);
    this.#timer ??= setInterval(() => this.#check(), 100);
    if (first) change();
    else this.#check();
  }
  #check() {
    let syncing = false;
    const open = this.#open;
    for (const [mirror, publish] of open) {
      if (mirror.error) {
        const error = mirror.error;
        open.delete(mirror);
        mirror.close();
        if (resourceDenied(error)) publish(undefined);
        if (this.#open !== open) return;
        this.failed(error);
        if (this.#open !== open) return;
        continue;
      }
      if (!mirror.synced) syncing = true;
    }
    if (!open.size) {
      clearInterval(this.#timer);
      this.#timer = undefined;
    }
    if (syncing !== this.#syncing) {
      this.#syncing = syncing;
      this.state(syncing);
    }
  }
  close() {
    clearInterval(this.#timer);
    this.#timer = undefined;
    const held = this.#open;
    this.#open = new Map();
    for (const mirror of held.keys()) mirror.close();
    this.#syncing = false;
  }
}
