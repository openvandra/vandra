const storageKey = (node: string) => `vandra.met.${node}`;

// met says whether the first launch has shown the Node its devices.
export function met(node: string): boolean {
  try {
    return localStorage.getItem(storageKey(node)) !== null;
  } catch {
    return true;
  }
}

export function rememberMet(node: string): void {
  try {
    localStorage.setItem(storageKey(node), "1");
  } catch {
    // Without storage the step shows again next time; nothing is lost.
  }
}
