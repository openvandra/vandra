import type { Remote } from "@openvandra/keywire/state";
import { type SearchResults, search } from "@vandra/app";
import { useEffect, useMemo, useState } from "react";
import { type Answer, latestSearch } from "./latestSearch.ts";

// useMentions is the Node's answer to what was said that mentions text,
// within project if given, once it answers the text as it now is.
export function useMentions(
  client: Remote,
  text: string,
  project = "",
): Answer<SearchResults> | undefined {
  const [answer, setAnswer] = useState<Answer<SearchResults>>();
  const searcher = useMemo(
    () => latestSearch((q) => search(client, q, 0, project), setAnswer),
    [client, project],
  );
  useEffect(() => () => searcher.stop(), [searcher]);
  useEffect(() => searcher.search(text), [searcher, text]);
  return answer?.text === text.trim() ? answer : undefined;
}
