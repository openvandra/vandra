import { Failure, type Remote } from "@bowl42/keywire/state";
import { Search01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type AppCommands, newId, type PastSession, type Session } from "@vandra/app";
import { type ReactNode, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { SearchHighlight } from "@/components/search-highlight";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import {
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemLink,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { MaskedTitle, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { relative } from "./PastSessions.tsx";
import { navigate, routeHref } from "./route.ts";
import { type Found, hitsFound, searchRoute } from "./search.ts";
import { useMentions } from "./useMentions.ts";

// PageSearch is a page's search box over its lists, which the page keeps
// to the titles that mention text, then what was said that mentions it,
// within project if given, on the Node of client.
export function PageSearch({
  text,
  onText,
  titles,
  client,
  project,
  sessions,
  history,
  commands,
  node,
  children,
}: {
  text: string;
  onText: (text: string) => void;
  // titles is how many rows the page still shows for text.
  titles: number;
  client: Remote;
  project?: string;
  sessions: Session[];
  history: PastSession[];
  commands: AppCommands;
  // node is the route's, where it is not the entry Node.
  node?: string;
  children: ReactNode;
}) {
  const query = text.trim();
  const answer = useMentions(client, query, project);
  const masked = useMasking();
  const [error, setError] = useState("");
  // A conversation no longer known has nothing to open.
  const mentions = answer?.out
    ? hitsFound(answer.out.hits, sessions, history).filter((f) => f.open)
    : [];
  const failed =
    answer?.error === undefined ||
    (answer.error instanceof Failure && answer.error.code === "unavailable")
      ? ""
      : t("search.failed", {
          error: answer.error instanceof Error ? answer.error.message : String(answer.error),
        });
  const open = async (f: Found) => {
    if (!f.open || "session" in f.open) return;
    const id = newId();
    const out = await commands.viewPast(id, f.open.past);
    if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
    navigate(searchRoute(id, query, f, node));
  };
  return (
    <>
      <InputGroup>
        <InputGroupAddon>
          <HugeiconsIcon icon={Search01Icon} strokeWidth={2} />
        </InputGroupAddon>
        <InputGroupInput
          type={masked ? "password" : "text"}
          value={text}
          maxLength={256}
          aria-label={t("search.title")}
          placeholder={t("search.title")}
          onChange={(e) => onText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape" && text) {
              e.preventDefault();
              onText("");
            }
          }}
        />
      </InputGroup>
      {children}
      {query && (failed || error) && <FieldError>{failed || error}</FieldError>}
      {query && mentions.length > 0 && (
        <AgentAppProjectSection title={t("search.mentions")}>
          <ItemGroup columns={1}>
            {mentions.map((f) => {
              const title = (
                <MaskedTitle maskedTitle={f.maskedTitle} title={f.title || t("session.untitled")} />
              );
              const target = f.open && "session" in f.open ? f.open.session : "";
              return (
                <Item key={f.key} role="listitem" size="compact">
                  <ItemMedia variant="icon" className="text-muted-foreground">
                    {agentIcon(f.agent)}
                  </ItemMedia>
                  <ItemContent className="min-w-0">
                    <ItemTitle>
                      {target ? (
                        <ItemLink href={routeHref(searchRoute(target, query, f, node))}>
                          {title}
                        </ItemLink>
                      ) : (
                        <ItemLink render={<button type="button" />} onClick={() => void open(f)}>
                          {title}
                        </ItemLink>
                      )}
                    </ItemTitle>
                    {f.hit && (
                      <ItemDescription className="truncate">
                        <SearchHighlight terms={[query]}>
                          {privateText(f.hit.before + f.hit.match + f.hit.after, masked)}
                        </SearchHighlight>
                      </ItemDescription>
                    )}
                  </ItemContent>
                  <ItemMeta>{f.atMs > 0 ? relative(f.atMs) : ""}</ItemMeta>
                </Item>
              );
            })}
          </ItemGroup>
        </AgentAppProjectSection>
      )}
      {query && titles === 0 && answer && mentions.length === 0 && !failed && (
        <EmptyNote label={t("search.noMatches")} />
      )}
    </>
  );
}
