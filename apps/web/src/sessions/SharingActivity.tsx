import { type AuditEvent, AuditKind, type Share } from "@vandra/app";
import { useState } from "react";
import { Empty, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import {
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import {
  Pagination,
  PaginationContent,
  PaginationItem,
  PaginationNext,
  PaginationPrevious,
} from "@/components/ui/pagination";
import { useMasking } from "../shared/Masked.tsx";
import { type MessageKey, t } from "../shared/messages.ts";
import { GuestName } from "./GuestName.tsx";
import { routeHref } from "./route.ts";
import { SharingChoice } from "./SharingChoice.tsx";
import {
  type AuditFilter,
  filterAudit,
  guestPersonKey,
  type Located,
  shareHex,
  sharePersonKey,
} from "./sharing.ts";
import { clock } from "./turns.ts";

const eventLabel = (kind: AuditKind) => t(`sharing.event${kind}` as MessageKey);
export function SharingActivity({
  events,
  shares,
  person,
  title,
}: {
  events: Located<AuditEvent>[];
  shares: Located<Share>[];
  person?: string;
  title: (node: string, session: string) => string;
}) {
  const masked = useMasking();
  const [page, setPage] = useState(0);
  const [filter, setFilter] = useState<AuditFilter>({});
  const people = new Map<string, { name: string; anonymous: boolean }>();
  for (const { node, row } of shares)
    if (row.grantee.length)
      people.set(sharePersonKey(node, row), {
        name: row.granteeName || shareHex(row.grantee).slice(0, 12),
        anonymous: row.anonymous,
      });
  for (const { node, row } of events)
    if (row.guest)
      people.set(guestPersonKey(node, row.guest), {
        name: row.guest.name || shareHex(row.guest.network).slice(0, 12) || t("share.guest"),
        anonymous: row.guest.anonymous,
      });
  const sessions = [
    ...new Map(
      events
        .filter((e) => e.row.session)
        .map((e) => [
          `${e.node}:${e.row.session}`,
          { value: `${e.node}:${e.row.session}`, label: title(e.node, e.row.session) },
        ]),
    ).values(),
  ];
  const filtered = filterAudit(events, shares, { ...filter, ...(person ? { person } : {}) });
  const pages = Math.max(1, Math.ceil(filtered.length / 100));
  const currentPage = Math.min(page, pages - 1);
  const shown = filtered.slice(currentPage * 100, (currentPage + 1) * 100);
  return (
    <div className="@container grid gap-6">
      <div className="grid gap-2 @xl:grid-cols-3">
        {!person && (
          <SharingChoice
            label={t("sharing.allPeople")}
            value={filter.person || "all"}
            choices={[
              { value: "all", label: t("sharing.allPeople") },
              ...[...people].map(([value, person]) => ({
                value,
                label: masked ? "***" : person.name,
                content: <GuestName name={person.name} anonymous={person.anonymous} />,
              })),
            ]}
            onChange={(value) => {
              setPage(0);
              setFilter((f) => ({ ...f, person: value === "all" ? undefined : value }));
            }}
          />
        )}
        <SharingChoice
          label={t("sharing.allConversations")}
          value={filter.session ? `${filter.node}:${filter.session}` : "all"}
          choices={[{ value: "all", label: t("sharing.allConversations") }, ...sessions]}
          onChange={(value) => {
            setPage(0);
            const at = value.indexOf(":");
            setFilter((f) => ({
              ...f,
              node: at < 0 ? undefined : value.slice(0, at),
              session: at < 0 ? undefined : value.slice(at + 1),
            }));
          }}
        />
        <SharingChoice
          label={t("sharing.allEvents")}
          value={filter.kind === undefined ? "all" : String(filter.kind)}
          choices={[
            { value: "all", label: t("sharing.allEvents") },
            ...Object.values(AuditKind)
              .filter((v): v is AuditKind => typeof v === "number" && v > 0)
              .map((v) => ({ value: String(v), label: eventLabel(v) })),
          ]}
          onChange={(value) => {
            setPage(0);
            setFilter((f) => ({ ...f, kind: value === "all" ? undefined : Number(value) }));
          }}
        />
      </div>
      {shown.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyTitle>{t("sharing.noActivity")}</EmptyTitle>
          </EmptyHeader>
        </Empty>
      ) : (
        <ItemGroup columns={1}>
          {shown.map(({ node, row }) => (
            <Item key={`${node}:${row.id}`} role="listitem" size="compact">
              <ItemContent className="min-w-0">
                <ItemTitle className="flex-wrap">
                  {row.guest && (
                    <a
                      className="hover:underline"
                      href={routeHref({ kind: "sharing", person: guestPersonKey(node, row.guest) })}
                    >
                      <GuestName
                        name={
                          row.guest.name ||
                          shareHex(row.guest.network).slice(0, 12) ||
                          t("share.guest")
                        }
                        anonymous={row.guest.anonymous}
                      />
                    </a>
                  )}
                  <span className="font-normal">{eventLabel(row.kind)}</span>
                </ItemTitle>
                <ItemDescription className="truncate">
                  <a href={routeHref({ kind: "conversation", id: row.session, node })}>
                    {title(node, row.session)}
                  </a>
                </ItemDescription>
                {(row.path || row.reason) && (
                  <ItemDescription className="line-clamp-none break-all text-xs">
                    {masked ? "***" : [row.path, row.reason].filter(Boolean).join(" · ")}
                  </ItemDescription>
                )}
              </ItemContent>
              <ItemMeta>
                <time dateTime={new Date(Number(row.atMs)).toISOString()}>
                  {clock(Number(row.atMs))}
                </time>
              </ItemMeta>
            </Item>
          ))}
        </ItemGroup>
      )}
      {pages > 1 && (
        <Pagination aria-label={t("sharing.pages")}>
          <PaginationContent>
            {currentPage > 0 && (
              <PaginationItem>
                <PaginationPrevious
                  href="#"
                  text={t("sharing.previous")}
                  aria-label={t("sharing.previous")}
                  onClick={(event) => {
                    event.preventDefault();
                    setPage(currentPage - 1);
                  }}
                />
              </PaginationItem>
            )}
            <PaginationItem className="text-muted-foreground text-xs tabular-nums">
              {t("sharing.page", { page: currentPage + 1, pages })}
            </PaginationItem>
            {currentPage < pages - 1 && (
              <PaginationItem>
                <PaginationNext
                  href="#"
                  text={t("sharing.next")}
                  aria-label={t("sharing.next")}
                  onClick={(event) => {
                    event.preventDefault();
                    setPage(currentPage + 1);
                  }}
                />
              </PaginationItem>
            )}
          </PaginationContent>
        </Pagination>
      )}
    </div>
  );
}
