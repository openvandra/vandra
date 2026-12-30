// RetryMessage is the Node's own message resuming a turn that failed for a
// passing reason: which attempt, of how many, and what it says.
export interface RetryMessage {
  attempt: number;
  of: number;
  text: string;
}

const retryTag = /^<vandra-retry attempt="(\d+)" of="(\d+)">([\s\S]*)<\/vandra-retry>$/;

const unescapeHTML = (s: string) =>
  s
    .replaceAll("&lt;", "<")
    .replaceAll("&gt;", ">")
    .replaceAll("&#34;", '"')
    .replaceAll("&#39;", "'")
    .replaceAll("&amp;", "&");

// retryMessage reads a user's message as the Node's resume, if it is one.
export function retryMessage(text: string): RetryMessage | undefined {
  const m = retryTag.exec(text.trim());
  if (!m) return undefined;
  return { attempt: Number(m[1]), of: Number(m[2]), text: unescapeHTML(m[3] ?? "") };
}
