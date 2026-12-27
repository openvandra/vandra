export const placeholder = "***";

// Keep home segments intact (a username can itself be an email). Each
// capturing split puts the hidden values at odd indices, even if repeated.
export function identifierParts(text: string) {
  let offset = 0;
  return text
    .split(/((?=[^\\/])(?<=(?:^|[\\/])(?:home|users)[\\/]+)[^\\/\r\n]+?(?=\s·\s|[\\/\r\n]|$))/gi)
    .flatMap((part, i) =>
      i % 2 ? [part] : part.split(/((?<![^\s@<>()[\],;])[^\s@<>()[\],;]+@[^\s@<>()[\],;]+)/g),
    )
    .map((text, i) => {
      const part = { text, offset, hidden: i % 2 === 1 };
      offset += text.length;
      return part;
    });
}

// Only for display labels. Raw paths still identify projects and files.
export function maskText(text: string): string {
  return identifierParts(text)
    .map((part) => (part.hidden ? placeholder : part.text))
    .join("");
}

export function maskFolder(name: string, path: string): string {
  // A shortened label can still start with the username, e.g. alex/src.
  const full = path
    .split(/[\\/]+/)
    .filter(Boolean)
    .join("/");
  if (
    full.endsWith(`/${name}`) &&
    /(?:^|\/)(?:home|users)$/i.test(full.slice(0, -name.length - 1))
  ) {
    return maskText(name.replace(/^[^/]+/, placeholder));
  }
  return maskText(name);
}
