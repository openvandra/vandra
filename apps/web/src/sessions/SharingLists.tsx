import { type Share, ShareState } from "@vandra/app";
import { StatusMark } from "@/components/status-mark";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemLink,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { GuestName } from "./GuestName.tsx";
import { relative } from "./PastSessions.tsx";
import { routeHref } from "./route.ts";
import type { SharedRow } from "./sharedRows.ts";
import { expiryLabel, levelLabel, scopeLabel, stateLabel } from "./shareLabels.ts";
import { type Located, shareHex, sharePersonKey } from "./sharing.ts";
export function SharedByMe({
  shares,
  now,
  busy,
  onRevoke,
}: {
  shares: Located<Share>[];
  now: number;
  busy: boolean;
  onRevoke: (share: Located<Share>) => void;
}) {
  if (!shares.length) return <EmptyNote label={t("share.empty")} />;
  const sorted = [...shares].sort((a, b) => Number(b.row.createdMs - a.row.createdMs));
  const revoke = (s: Located<Share>) => (
    <Button
      variant="ghost"
      size="sm"
      disabled={busy || (s.row.state !== ShareState.ACTIVE && s.row.state !== ShareState.PENDING)}
      onClick={() => onRevoke(s)}
    >
      {t("share.revoke")}
    </Button>
  );
  const person = (row: Share, node: string) =>
    row.grantee.length ? (
      <a
        className="inline-flex shrink-0 font-medium hover:underline"
        href={routeHref({ kind: "sharing", person: sharePersonKey(node, row) })}
      >
        <GuestName
          name={row.granteeName || shareHex(row.grantee).slice(0, 12)}
          anonymous={row.anonymous}
        />
      </a>
    ) : (
      <span className="shrink-0">{t("share.link")}</span>
    );
  const expires = (row: Share) =>
    expiryLabel(row.state === ShareState.PENDING ? row.redeemByMs : row.expiresMs);
  return (
    <>
      <ItemGroup className="sm:hidden">
        {sorted.map((s) => (
          <Item key={`${s.node}:${shareHex(s.row.id)}`} role="listitem" size="compact">
            <ItemContent className="min-w-0">
              <ItemTitle>
                {person(s.row, s.node)}
                <a
                  className="min-w-0 flex-1 truncate font-normal text-muted-foreground hover:underline"
                  href={routeHref({ kind: "conversation", id: s.row.session, node: s.node })}
                >
                  <Masked value={s.row.title || s.row.session} />
                </a>
              </ItemTitle>
              <ItemDescription className="flex flex-wrap items-center gap-1 text-xs">
                <Badge variant="outline">{levelLabel(s.row.level)}</Badge>
                <span>
                  · {expires(s.row)} · {stateLabel(s.row.state)}
                </span>
              </ItemDescription>
            </ItemContent>
            <ItemActions>{revoke(s)}</ItemActions>
          </Item>
        ))}
      </ItemGroup>
      <div className="hidden min-w-0 sm:block">
        <Table>
          <TableHeader>
            <TableRow>
              {[
                "share.person",
                "sharing.conversation",
                "share.level",
                "share.scope",
                "share.expires",
                "share.lastSeen",
                "share.state",
              ].map((k) => (
                <TableHead key={k}>{t(k as Parameters<typeof t>[0])}</TableHead>
              ))}
              <TableHead>
                <span className="sr-only">{t("share.revoke")}</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {sorted.map((s) => {
              const { row, node } = s;
              return (
                <TableRow key={`${node}:${shareHex(row.id)}`}>
                  <TableCell>
                    <div className="flex items-center gap-2">
                      <StatusMark
                        tone={row.guests > 0 ? "success" : "neutral"}
                        label={stateLabel(row.state)}
                      />
                      {person(row, node)}
                    </div>
                  </TableCell>
                  <TableCell>
                    <a
                      className="block max-w-64 truncate hover:underline"
                      href={routeHref({ kind: "conversation", id: row.session, node })}
                    >
                      <Masked value={row.title || row.session} />
                    </a>
                  </TableCell>
                  <TableCell>
                    <Badge variant="outline">{levelLabel(row.level)}</Badge>
                  </TableCell>
                  <TableCell>{scopeLabel(row.scope)}</TableCell>
                  <TableCell>{expires(row)}</TableCell>
                  <TableCell>
                    {row.guests > 0
                      ? t("share.active")
                      : row.lastSeenMs
                        ? relative(Number(row.lastSeenMs), now)
                        : t("sharing.unknown")}
                  </TableCell>
                  <TableCell>{stateLabel(row.state)}</TableCell>
                  <TableCell>{revoke(s)}</TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      </div>
    </>
  );
}
export function SharedWithMe({
  shares,
  busy,
  onRemove,
}: {
  shares: SharedRow[];
  busy: boolean;
  onRemove: (share: SharedRow) => void;
}) {
  if (!shares.length) return <EmptyNote label={t("sharing.noIncoming")} />;
  return (
    // Columns: who shared it, its level, until when, and its button.
    <ItemGroup columns={4}>
      {shares.map((s) => (
        <Item key={shareHex(s.shared.id)} role="listitem" size="compact">
          <ItemContent className="min-w-0">
            <ItemTitle>
              <ItemLink href={routeHref({ kind: "shared", id: shareHex(s.shared.id) })}>
                <Masked value={(s.shared.grant?.title || s.shared.grant?.session) ?? ""} />
              </ItemLink>
            </ItemTitle>
          </ItemContent>
          <ItemMeta align="start" className="max-w-28 truncate">
            {/* Above the row's link. */}
            <a
              className="relative hover:underline"
              href={routeHref({
                kind: "sharing",
                person: shareHex(s.shared.reach?.network ?? new Uint8Array()),
              })}
            >
              <Masked value={s.shared.grant?.sharer || t("share.guest")} />
            </a>
          </ItemMeta>
          <ItemMeta align="start">
            <Badge variant="outline">{levelLabel(s.shared.grant?.level ?? 1)}</Badge>
          </ItemMeta>
          <ItemMeta align="start">{expiryLabel(s.shared.grant?.expiresMs ?? 0n)}</ItemMeta>
          <ItemActions>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => onRemove(s)}>
              {t("queue.remove")}
            </Button>
          </ItemActions>
        </Item>
      ))}
    </ItemGroup>
  );
}
