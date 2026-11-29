import { type FileChange, FileChangeKind } from "@vandra/app";

// unifiedDiff is a change to one file as a unified diff with its file
// headers. An agent may give a new or deleted file's content rather than a
// diff, and an update's hunks without headers.
export function unifiedDiff(c: FileChange): string {
  const from = `a/${c.path}`;
  const to = `b/${c.movePath || c.path}`;
  if (/^(---|diff) /m.test(c.diff)) return c.diff;
  if (/^@@ /m.test(c.diff)) return `--- ${from}\n+++ ${to}\n${c.diff}`;
  const lines = c.diff === "" ? [] : c.diff.replace(/\n$/, "").split("\n");
  const n = lines.length;
  if (c.kind === FileChangeKind.ADD)
    return [`--- /dev/null`, `+++ ${to}`, `@@ -0,0 +1,${n} @@`, ...lines.map((l) => `+${l}`)]
      .join("\n")
      .concat("\n");
  if (c.kind === FileChangeKind.DELETE)
    return [`--- ${from}`, `+++ /dev/null`, `@@ -1,${n} +0,0 @@`, ...lines.map((l) => `-${l}`)]
      .join("\n")
      .concat("\n");
  return `--- ${from}\n+++ ${to}\n${c.diff}`;
}
