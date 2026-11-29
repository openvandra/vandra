// The theme's dark colours apply under a `.dark` ancestor. The class follows
// the scheme chosen in this browser, or the system setting until one is;
// applied is told each time it changes.
export interface SchemeQuery {
  readonly matches: boolean;
  addEventListener(type: "change", listener: () => void): void;
  removeEventListener(type: "change", listener: () => void): void;
}

export type Scheme = "system" | "light" | "dark";
const order: Scheme[] = ["system", "light", "dark"];
const key = "vandra.colorScheme";

export const nextScheme = (scheme: Scheme): Scheme =>
  order[(order.indexOf(scheme) + 1) % order.length]!;

export interface ColorScheme {
  readonly scheme: Scheme;
  set(scheme: Scheme): void;
  subscribe(listener: () => void): () => void;
  dispose(): void;
}

export function followColorScheme(
  query: SchemeQuery,
  root: { classList: Pick<DOMTokenList, "toggle"> },
  applied: () => void = () => {},
  store?: Pick<Storage, "getItem" | "setItem">,
): ColorScheme {
  const saved = store?.getItem(key);
  let scheme: Scheme = order.includes(saved as Scheme) ? (saved as Scheme) : "system";
  const listeners = new Set<() => void>();
  const apply = () => {
    root.classList.toggle("dark", scheme === "dark" || (scheme === "system" && query.matches));
    applied();
  };
  apply();
  query.addEventListener("change", apply);
  return {
    get scheme() {
      return scheme;
    },
    set(next) {
      scheme = next;
      store?.setItem(key, next);
      apply();
      for (const l of listeners) l();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    dispose: () => query.removeEventListener("change", apply),
  };
}
