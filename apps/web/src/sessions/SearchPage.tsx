import { Failure } from "@bowl42/keywire/state";
import { newId, type SearchResults, search } from "@vandra/app";
import { useEffect, useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { SearchHighlight } from "@/components/search-highlight";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Empty, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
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
import { focusOnOpen } from "../shared/focusOnOpen.ts";
import { Masked, MaskedTitle, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { ItemsSkeleton } from "../shared/Skeletons.tsx";
import { agentIcon } from "./agentIcon.tsx";
import type { NodeModel } from "./nodeModels.ts";
import { relative } from "./PastSessions.tsx";
import { navigate, type Route, routeHref } from "./route.ts";
import { type Found, found, searchRoute } from "./search.ts";

// wait is how long typing pauses before the Node is asked.
const wait = 250;

// Machine is a machine searched: its key, name and what it has.
export type Machine = { key: string; name: string; model: NodeModel };

// Answer is what a machine answered a search with, or why it did not.
type Answer = { key: string; out?: SearchResults; error?: string };

// SearchPage finds the conversations that mention some text, in what was
// said or in their titles, on every machine and in their agents' own
// history; here is the machine the app is of.
export function SearchPage({
  machines,
  here,
  text: initial,
}: {
  machines: Machine[];
  here: string;
  text: string;
}) {
  const [text, setText] = useState(initial);
  const [results, setResults] = useState<{ text: string; answers: Answer[] }>();
  const masked = useMasking();
  const [error, setError] = useState("");
  const asked = text.trim();
  const terms = useMemo(() => [asked], [asked]);
  // Asked again only as machines come and go, not as what they hold changes.
  const clientKey = machines.map((m) => m.key).join(",");
  // biome-ignore lint/correctness/useExhaustiveDependencies: keyed by the machines
  const clients = useMemo(
    () => machines.map((m) => ({ key: m.key, client: m.model.client })),
    [clientKey],
  );
  useEffect(() => {
    // The address keeps what is looked for, without a step back per key.
    window.history.replaceState(null, "", routeHref({ kind: "search", text: masked ? "" : asked }));
    if (asked === "") return;
    let current = true;
    const timer = setTimeout(() => {
      void Promise.all(
        clients.map(({ key, client }) =>
          search(client, asked).then(
            (out): Answer => ({ key, out }),
            (e: unknown): Answer => ({
              key,
              error:
                e instanceof Failure && e.code === "unavailable"
                  ? t("search.unavailable")
                  : t("search.failed", { error: e instanceof Error ? e.message : String(e) }),
            }),
          ),
        ),
      ).then((answers) => {
        if (!current) return;
        setResults({ text: asked, answers });
        setError(
          answers.length > 0 && answers.every((a) => a.error) ? (answers[0]?.error ?? "") : "",
        );
      });
    }, wait);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [clients, asked, masked]);
  const answers = results && results.text === asked ? results.answers : undefined;
  const byKey = new Map(machines.map((m) => [m.key, m]));
  // This machine's first, then the others' as the sidebar has them.
  const rows: { machine: Machine; f: Found }[] =
    asked === "" || !answers
      ? []
      : answers.flatMap(({ key, out }) => {
          const machine = byKey.get(key);
          if (!machine || !out) return [];
          const { sessions, history } = machine.model;
          return found(asked, out.hits, sessions, history).map((f) => ({ machine, f }));
        });
  const partial = answers?.some((a) => a.out?.partial || a.error) ?? false;
  const routeOn = (machine: Machine, id: string, result: Found): Route =>
    searchRoute(id, asked, result, machine.key === here ? undefined : machine.key);
  const go = async (machine: Machine, f: Found) => {
    if (!f.open || "session" in f.open) return;
    const id = newId();
    const out = await machine.model.commands.viewPast(id, f.open.past);
    if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
    navigate(routeOn(machine, id, f));
  };
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={t("search.title")}>
        <Input
          type={masked ? "password" : "text"}
          value={text}
          autoFocus={focusOnOpen()}
          maxLength={256}
          aria-label={t("search.label")}
          placeholder={t("search.placeholder")}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape" && text) {
              e.preventDefault();
              setText("");
            }
          }}
        />
        {error && <FieldError>{error}</FieldError>}
        {asked !== "" && !answers && !error && <ItemsSkeleton />}
        {partial && !error && (
          <Alert>
            <AlertDescription>{t("search.partial")}</AlertDescription>
          </Alert>
        )}
        {answers && !error && rows.length === 0 && (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>{t("search.none")}</EmptyTitle>
            </EmptyHeader>
          </Empty>
        )}
        {rows.length > 0 && (
          <ItemGroup columns={2}>
            {rows.map(({ machine, f }) => {
              const title = (
                <MaskedTitle maskedTitle={f.maskedTitle} title={f.title || t("session.untitled")} />
              );
              return (
                <Item key={`${machine.key}:${f.key}`} role="listitem" size="compact">
                  <ItemMedia
                    variant="icon"
                    className="text-muted-foreground"
                    title={machine.model.agents.find((a) => a.id === f.agent)?.name || f.agent}
                  >
                    {agentIcon(f.agent)}
                  </ItemMedia>
                  <ItemContent className="min-w-0">
                    <ItemTitle>
                      {!f.open ? (
                        title
                      ) : "session" in f.open ? (
                        <ItemLink href={routeHref(routeOn(machine, f.open.session, f))}>
                          {title}
                        </ItemLink>
                      ) : (
                        <ItemLink
                          render={<button type="button" />}
                          onClick={() => void go(machine, f)}
                        >
                          {title}
                        </ItemLink>
                      )}
                    </ItemTitle>
                    {f.hit && (
                      <ItemDescription>
                        <SearchHighlight terms={terms}>
                          {privateText(f.hit.before + f.hit.match + f.hit.after, masked)}
                        </SearchHighlight>
                      </ItemDescription>
                    )}
                  </ItemContent>
                  {machines.length > 1 && (
                    <ItemMeta className="max-sm:hidden">
                      <Masked value={machine.name} />
                    </ItemMeta>
                  )}
                  <ItemMeta className="max-sm:hidden">
                    {f.hit && f.hit.matches > 1 ? t("search.matches", { n: f.hit.matches }) : ""}
                  </ItemMeta>
                  <ItemMeta>{f.atMs > 0 ? relative(f.atMs) : ""}</ItemMeta>
                </Item>
              );
            })}
          </ItemGroup>
        )}
      </AgentAppPage>
    </>
  );
}
