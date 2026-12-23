// Match the whole Node error. Even a familiar prefix can introduce
// provider text, a local path or process output.
const nodeErrors = new Set([
  "pi ended",
  "pi: nothing to compact yet",
  "pi: the held turn exceeded its replay limit",
  "pi did not load Vandra's extension",
  "acp: connection closed",
  "acp: malformed message",
  "acp: message too large",
  "acp: Internal error (-32603)",
  "context deadline exceeded",
  "context canceled",
]);

export function nodeError(error: string) {
  return nodeErrors.has(error) ? ` error=${error}` : "";
}

export type ErrorSource = "runtime" | "rejection" | "render";

export function browserError(value: unknown, componentStack = "") {
  const error =
    value instanceof Error
      ? `${value.name}: ${value.message}`
      : typeof value === "string"
        ? value
        : "Error";
  // Keep only fixed text. The rest of a browser error can name a property,
  // a URL or a function taken from user data.
  const type =
    /^(TypeError|RangeError|ReferenceError|SyntaxError|NetworkError|AbortError):/.exec(
      error,
    )?.[1] ?? "Error";
  const message = error
    .slice(0, 256)
    .split("\n", 1)[0]
    ?.replace(/^[a-zA-Z]+: /, "");
  const known = [
    "Failed to fetch dynamically imported module",
    "Importing a module script failed",
    "error loading dynamically imported module",
    "Failed to fetch",
    "Cannot read properties of undefined",
    "Cannot read properties of null",
    "Maximum call stack size exceeded",
    "Network unavailable",
    "Guest connection closed",
    "Sharing Node is unreachable",
  ].find(
    (text) =>
      message === text || message?.startsWith(`${text}: `) || message?.startsWith(`${text} (`),
  );
  // V8 repeats the message, including any embedded newlines, before its frames.
  // Never scan a thrown string or that header for coordinates.
  const stack =
    value instanceof Error && typeof value.stack === "string" ? value.stack.slice(0, 4000) : "";
  const header = error.slice(0, 4000);
  const trace = stack.startsWith(header) ? stack.slice(header.length) : stack;
  const frames = [
    ...`${trace}\n${componentStack.slice(0, 4000)}`
      .slice(0, 4000)
      .matchAll(
        /^(?:[ \t]*at[ \t]+|[^\s@]*@)[^\r\n]*?\.(?:m?js|tsx?)(?:\?[^\s:)]{1,128})?:(\d{1,7}):(\d{1,7})\)?$/gm,
      ),
  ].slice(0, 6);
  return [
    known ? `${type}: ${known}` : type,
    ...frames.map(([, line, col]) => `at <script>:${line}:${col}`),
  ].join(" ");
}
