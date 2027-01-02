import { type Share, ShareLevel, ShareState } from "@vandra/app";
import {
  Badge,
  Button,
  StatusMark,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  Text,
} from "agentui/native";
import { Scroll, View } from "nsh";
import { sharedText } from "./messages.ts";
import { type Located, shareHex } from "./sharing.ts";

export function SharingOutgoingTable(props: {
  shares: readonly Located<Share>[];
  busy?: boolean;
  pendingActions?: ReadonlySet<string>;
  onOpenSession?: (node: string, id: string) => void;
  onRevoke?: (node: string, id: Uint8Array) => void;
}) {
  const level = (value: ShareLevel) =>
    sharedText(
      value === ShareLevel.MESSAGE
        ? "guest.message"
        : value === ShareLevel.APPROVE
          ? "guest.approve"
          : value === ShareLevel.MANAGE
            ? "guest.manage"
            : "guest.view",
    );
  const expires = (value: bigint) => {
    if (!value) return sharedText("share.never");
    const at = new Date(Number(value));
    const now = new Date();
    return at.toDateString() === now.toDateString()
      ? at.toLocaleTimeString(undefined, { timeStyle: "short" })
      : at.toLocaleString(undefined, {
          month: "short",
          day: "numeric",
          ...(at.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }),
          hour: "numeric",
          minute: "2-digit",
        });
  };
  return (
    <Scroll horizontal keyboardShouldPersistTaps="handled" class="w-full" testID="outgoing-shares">
      <Table class="w-303 shrink-0">
        <TableHeader>
          <TableRow>
            <TableHead class="w-63 shrink-0">
              <Text size="sm">{sharedText("share.person")}</Text>
            </TableHead>
            <TableHead class="w-68 shrink-0">
              <Text size="sm">{sharedText("sharing.conversation")}</Text>
            </TableHead>
            <TableHead class="w-24 shrink-0">
              <Text size="sm">{sharedText("share.level")}</Text>
            </TableHead>
            <TableHead class="w-36 shrink-0">
              <Text size="sm">{sharedText("share.scope")}</Text>
            </TableHead>
            <TableHead class="w-36 shrink-0">
              <Text size="sm">{sharedText("share.expires")}</Text>
            </TableHead>
            <TableHead class="w-28 shrink-0">
              <Text size="sm">{sharedText("share.lastSeen")}</Text>
            </TableHead>
            <TableHead class="w-24 shrink-0">
              <Text size="sm">{sharedText("share.state")}</Text>
            </TableHead>
            <TableHead class="w-24 shrink-0">
              <Text size="sm">{sharedText("share.revoke")}</Text>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <Each of={props.shares.toSorted((a, b) => Number(b.row.createdMs - a.row.createdMs))}>
            {(entry) => (
              <TableRow>
                <TableCell class="w-63 shrink-0">
                  <View class="flex-row items-center gap-2">
                    <StatusMark
                      tone={entry().row.guests > 0 ? "success" : "neutral"}
                      label={sharedText(entry().row.guests > 0 ? "share.active" : "share.lastSeen")}
                    />
                    <Text size="sm" class="min-w-0 shrink line-clamp-1">
                      {entry().row.granteeName ||
                        (entry().row.grantee.length
                          ? shareHex(entry().row.grantee).slice(0, 12)
                          : sharedText("share.link"))}
                    </Text>
                    <If when={entry().row.grantee.length && entry().row.anonymous}>
                      <Badge variant="outline">{sharedText("guest.anonymous")}</Badge>
                    </If>
                  </View>
                </TableCell>
                <TableCell class="w-68 shrink-0">
                  <Button
                    variant="link"
                    size="sm"
                    class="w-full justify-start overflow-hidden"
                    disabled={!props.onOpenSession}
                    onPress={() => props.onOpenSession?.(entry().node, entry().row.session)}
                  >
                    {entry().row.title || entry().row.session}
                  </Button>
                </TableCell>
                <TableCell class="w-24 shrink-0">
                  <Badge variant="outline">{level(entry().row.level)}</Badge>
                </TableCell>
                <TableCell class="w-36 shrink-0">
                  <Text size="sm">
                    {sharedText(
                      entry().row.scope?.kind.case === "from"
                        ? "guest.from"
                        : entry().row.scope?.kind.case === "snapshot"
                          ? "share.snapshot"
                          : "guest.whole",
                    )}
                  </Text>
                </TableCell>
                <TableCell class="w-36 shrink-0">
                  <Text size="sm">
                    {expires(
                      entry().row.state === ShareState.PENDING
                        ? entry().row.redeemByMs
                        : entry().row.expiresMs,
                    )}
                  </Text>
                </TableCell>
                <TableCell class="w-28 shrink-0">
                  <Text size="sm">
                    {entry().row.guests > 0
                      ? sharedText("share.active")
                      : entry().row.lastSeenMs
                        ? new Date(Number(entry().row.lastSeenMs)).toLocaleDateString()
                        : sharedText("sharing.unknown")}
                  </Text>
                </TableCell>
                <TableCell class="w-24 shrink-0">
                  <Text size="sm">
                    {sharedText(
                      entry().row.state === ShareState.ACTIVE
                        ? "share.active"
                        : entry().row.state === ShareState.REVOKED
                          ? "share.revoked"
                          : entry().row.state === ShareState.EXPIRED
                            ? "share.expired"
                            : "share.pending",
                    )}
                  </Text>
                </TableCell>
                <TableCell class="w-24 shrink-0">
                  <If
                    when={
                      props.onRevoke &&
                      (entry().row.state === ShareState.ACTIVE ||
                        entry().row.state === ShareState.PENDING)
                    }
                  >
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={
                        props.busy ||
                        props.pendingActions?.has(`revoke:${shareHex(entry().row.id)}`)
                      }
                      onPress={() => props.onRevoke?.(entry().node, entry().row.id)}
                    >
                      {sharedText("share.revoke")}
                    </Button>
                  </If>
                </TableCell>
              </TableRow>
            )}
          </Each>
        </TableBody>
      </Table>
    </Scroll>
  );
}
