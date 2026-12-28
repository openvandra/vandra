import { refLabel, refPrefix, scanRefs } from "@vandra/app";
import { replySession } from "../client/native-links.ts";

const blockLimit = 32 * 1024;

export function replyTags(text: string) {
  if (text.length > blockLimit || new TextEncoder().encode(text).length > blockLimit) return [];
  return scanRefs(text).flatMap(({ start, end, tag }) => {
    if (!tag) return [];
    const { uri = "", title, project, node, agent } = tag.attrs;
    if (!replySession(uri)) return [];
    const label = title || project || node || agent ? refLabel(tag) : undefined;
    return [{ start, end, label, url: uri }];
  });
}

// Hold the current line's unfinished element even in code and even if it
// has already exceeded the protocol's validation limit.
export function pendingRef(text: string) {
  const at = text.lastIndexOf("<");
  if (at < 0) return "";
  const tail = text.slice(at);
  return refPrefix(tail) || (/^<vandra-(ref|start)[ \t/]/.test(tail) && !/[\r\n]|\/>/.test(tail))
    ? tail
    : "";
}
