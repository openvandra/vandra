// normalizeNodePath drops trailing separators while keeping root paths
// ("/" or "C:\\") intact so cleanAbs on the Node accepts directory links.
export function normalizeNodePath(path: string): string {
  if (/^[A-Za-z]:[\\/]+$/.test(path)) return path.slice(0, 3);
  const trimmed = path.replace(/[\\/]+$/, "");
  return trimmed === "" && path.startsWith("/") ? "/" : trimmed || path;
}

// In agent replies a single leading slash denotes a path on the agent's
// machine. Two slashes are reserved for protocol-relative web addresses.
// A query, a fragment or a trailing line, such as "#L42" or ":42:7", is
// not part of the path.
export function localLinkPath(href: string): string | undefined {
  if (!href.startsWith("/") || href.length === 1 || /^\/[/\\]/.test(href)) return undefined;
  const raw = href.replace(/[?#].*$/, "").replace(/:\d+(:\d+)?$/, "");
  try {
    return normalizeNodePath(decodeURIComponent(raw));
  } catch {
    return normalizeNodePath(raw);
  }
}

// localPathKind is what a path most likely names, from its words alone: an
// app bundle, a folder (a trailing slash, or a last part without an
// extension), or a file. It picks the icon; the Mac app checks what is
// really there.
export function localPathKind(path: string): "app" | "folder" | "file" {
  if (/\.app\/?$/i.test(path)) return "app";
  if (path.endsWith("/")) return "folder";
  return path.slice(path.lastIndexOf("/") + 1).includes(".") ? "file" : "folder";
}
