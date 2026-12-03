import { ArrowRight01Icon, UserCircleIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Item, ItemContent, ItemLink, ItemMedia, ItemTitle } from "@/components/ui/item";
import { Separator } from "@/components/ui/separator";
import { type OIDCTarget, startOIDC } from "../node/oidc.ts";
import { useMessages } from "../shared/useMessages.ts";

export function OIDCPairing({ target }: { target?: OIDCTarget | undefined }) {
  const t = useMessages();
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  if (!target) return null;
  const host = new URL(target.origin).host;
  async function start(node: OIDCTarget, provider: string) {
    setFailed(false);
    setBusy(true);
    try {
      await startOIDC(node, provider);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="flex w-full flex-col gap-3">
      <Separator />
      <p className="wrap-break-word text-muted-foreground text-sm">
        {t("pair.oidcTarget", { host: host })}
      </p>
      <ul className="flex flex-col gap-2">
        {target.providers.map(({ id, name }) => (
          <li key={id}>
            <Item variant="muted">
              <ItemMedia variant="icon" aria-hidden="true">
                <HugeiconsIcon icon={UserCircleIcon} strokeWidth={2} />
              </ItemMedia>
              <ItemContent>
                <ItemTitle>
                  <ItemLink
                    render={
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void start(target, id)}
                      />
                    }
                  >
                    {t("pair.withOIDC", { name })}
                  </ItemLink>
                </ItemTitle>
              </ItemContent>
              <ItemMedia variant="icon" className="text-muted-foreground" aria-hidden="true">
                <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} className="rtl:rotate-180" />
              </ItemMedia>
            </Item>
          </li>
        ))}
      </ul>
      {failed && (
        <p role="status" className="text-muted-foreground text-sm">
          {t("pair.oidcFailed")}
        </p>
      )}
      {target.origin !== location.origin && (
        <Button variant="link" render={<a href={target.origin} />}>
          {t("address.open", { page: host })}
        </Button>
      )}
    </div>
  );
}
