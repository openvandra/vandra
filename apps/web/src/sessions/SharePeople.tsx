import { type Share, ShareState } from "@vandra/app";
import { useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { GuestName } from "./GuestName.tsx";
import { expiryLabel, levelLabel, stateLabel } from "./shareLabels.ts";
import { shareHex } from "./sharing.ts";
export function SharePeople({
  shares,
  onRevoke,
}: {
  shares: Share[];
  onRevoke: (share: Share) => Promise<void>;
}) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const revoke = async (share: Share) => {
    setBusy(shareHex(share.id));
    setError("");
    try {
      await onRevoke(share);
    } catch (e) {
      setError(t("share.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy("");
    }
  };
  const visible = shares.filter(
    (s) => s.state === ShareState.ACTIVE || s.state === ShareState.PENDING,
  );
  return (
    <div className="grid gap-3">
      {error && <FieldError>{error}</FieldError>}
      {visible.length === 0 && <EmptyNote label={t("share.empty")} />}
      {visible.length > 0 && (
        <ItemGroup columns={3}>
          {visible.map((share) => (
            <Item key={shareHex(share.id)} role="listitem" size="compact">
              <ItemMedia variant="icon">
                <StatusMark
                  tone={share.guests > 0 ? "success" : "neutral"}
                  label={stateLabel(share.state)}
                />
              </ItemMedia>
              <ItemContent className="min-w-0">
                <ItemTitle>
                  <GuestName
                    name={
                      share.granteeName ||
                      (share.grantee.length
                        ? shareHex(share.grantee).slice(0, 12)
                        : t("share.link"))
                    }
                    anonymous={share.anonymous}
                  />
                </ItemTitle>
              </ItemContent>
              <ItemMeta align="start">{expiryLabel(share.expiresMs)}</ItemMeta>
              <ItemMeta align="start">
                <Badge variant="outline">{levelLabel(share.level)}</Badge>
              </ItemMeta>
              <ItemActions>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={busy !== ""}
                  onClick={() => void revoke(share)}
                >
                  {t("share.revoke")}
                </Button>
              </ItemActions>
            </Item>
          ))}
        </ItemGroup>
      )}
    </div>
  );
}
