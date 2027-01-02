const attachedLine = /^\[Attached: (.+)\]$/;

// Strip trailing "[Attached: path]" lines the Node appended for this prompt's files.
export function stripAttachedLines(
  text: string,
  files?: readonly { readonly name: string }[],
): string {
  if (!files?.length) return text;
  const lines = text.split("\n");
  let end = lines.length;
  while (end > 0) {
    const path = attachedLine.exec(lines[end - 1] ?? "")?.[1];
    if (!path || !files.some((file) => file.name === path.split("/").at(-1))) break;
    end--;
  }
  return end === lines.length ? text : lines.slice(0, end).join("\n").replace(/\n+$/, "");
}
