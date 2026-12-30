function separator(path: string): string {
  return /^[A-Za-z]:\\/.test(path) ? "\\" : "/";
}

export function looksAbsolute(path: string): boolean {
  return path.startsWith("/") || /^[A-Za-z]:[\\/]/.test(path);
}

// A picker's place can have an opaque id before it resolves to a directory.
export function folderPath(id: string): string {
  return looksAbsolute(id) ? id : "";
}

export function childPath(dir: string, name: string): string {
  const sep = separator(dir);
  return `${dir.endsWith(sep) ? dir : dir + sep}${name}`;
}

export function crumbs(path: string): { name: string; path: string }[] {
  if (!looksAbsolute(path)) return [];
  const sep = separator(path);
  const root = path.startsWith("/") ? "/" : path.slice(0, 3);
  const result = [{ name: root, path: root }];
  let current = root;
  for (const name of path.slice(root.length).split(sep).filter(Boolean)) {
    current = childPath(current, name);
    result.push({ name, path: current });
  }
  return result;
}

export function parentOf(path: string): string {
  return crumbs(path).at(-2)?.path ?? "";
}
