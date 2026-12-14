const key = "vandra.sidebar.folds";
const limit = 1024;

function folds(value: unknown): Record<string, boolean> {
  if (!value || typeof value !== "object" || Array.isArray(value)) return {};
  return Object.fromEntries(
    Object.entries(value)
      .filter(
        ([id, open]) =>
          id.startsWith("vandra://") && id.endsWith(":folded") && typeof open === "boolean",
      )
      .slice(-limit),
  );
}

export function readSidebarFolds() {
  try {
    return folds(JSON.parse(localStorage.getItem(key) ?? "{}"));
  } catch {
    return {};
  }
}

export function saveSidebarFolds(choices: Record<string, boolean>) {
  try {
    localStorage.setItem(key, JSON.stringify(folds(choices)));
  } catch {
    // The fold provider still remembers choices for the current visit.
  }
}
