const key = "vandra.railLabels";

export function readRailLabels(): boolean {
  try {
    return localStorage.getItem(key) === "true";
  } catch {
    return false;
  }
}

export function rememberRailLabels(shown: boolean): void {
  try {
    localStorage.setItem(key, String(shown));
  } catch {
    // The choice still holds for this page when storage is unavailable.
  }
}
