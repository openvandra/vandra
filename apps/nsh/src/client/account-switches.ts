import { signal } from "nsh";

export class AccountSwitches {
  readonly #pending = new Map<string, { target: string }>();
  readonly #errors = new Map<string, string>();
  readonly #version = signal(0);

  target(scope: string) {
    this.#version();
    return this.#pending.get(scope)?.target;
  }

  error(scope: string) {
    this.#version();
    return this.#errors.get(scope);
  }

  dismiss(scope: string) {
    if (this.#errors.delete(scope)) this.#notify();
  }

  begin(scope: string, target: string) {
    const attempt = { target };
    this.#pending.set(scope, attempt);
    this.#errors.delete(scope);
    this.#notify();
    return (error?: string) => {
      // A removed node can be admitted again before its old command settles.
      if (this.#pending.get(scope) !== attempt) return;
      this.#pending.delete(scope);
      if (error) {
        this.#errors.set(scope, error);
        if (this.#errors.size > 64) this.#errors.delete(this.#errors.keys().next().value!);
      }
      this.#notify();
    };
  }

  prune(keep: (network: string, node: string) => boolean) {
    let changed = false;
    for (const records of [this.#pending, this.#errors]) {
      for (const scope of records.keys()) {
        const [network, node] = scope.split("/", 2);
        if (network && node && keep(network, node)) continue;
        records.delete(scope);
        changed = true;
      }
    }
    if (changed) this.#notify();
  }

  #notify() {
    this.#version.set(this.#version() + 1);
  }
}
