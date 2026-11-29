// The folder picker's column widths, by depth in CSS px, kept across
// dialogs and launches.
const key = "vandra.folderColumns";
const maxDepths = 32;

export function readColumnWidths(): Record<number, number> {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(key) ?? "null");
    if (!value || typeof value !== "object") return {};
    return Object.fromEntries(
      Object.entries(value)
        .slice(0, maxDepths)
        .filter(
          ([depth, px]) =>
            /^\d+$/.test(depth) && typeof px === "number" && Number.isFinite(px) && px > 0,
        )
        .map(([depth, px]) => [Number(depth), px as number]),
    );
  } catch {
    return {};
  }
}

export function rememberColumnWidths(widths: Record<number, number>): void {
  try {
    localStorage.setItem(key, JSON.stringify(widths));
  } catch {
    // The picker still works at its default widths without storage.
  }
}
