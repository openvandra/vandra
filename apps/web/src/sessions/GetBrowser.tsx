import type { Remote } from "@openvandra/keywire/state";
import {
  BrowserState,
  browserCollection,
  checkBrowser,
  decodeBrowser,
  downloadBrowser,
} from "@vandra/app";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Spinner } from "@/components/ui/spinner";
import { useCollection } from "../node/hooks.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { useMessages } from "../shared/useMessages.ts";

// GetBrowser offers, for a page to open on a Node with no browser, to
// fetch one, to show it here anyway, or in a tab of its own. ready runs
// once the Node has one.
export function GetBrowser({
  client,
  url,
  newTab,
  ready,
  frame,
}: {
  client: Remote;
  url: string;
  newTab: boolean;
  ready: () => void;
  frame: () => void;
}) {
  const t = useMessages();
  const row = useCollection(client, browserCollection)?.[0];
  const browser = row && decodeBrowser(row.data);
  const [error, setError] = useState("");
  const found = browser?.state === BrowserState.FOUND;
  useEffect(() => {
    if (found) ready();
  }, [found, ready]);
  // Coming back, as from installing one, the Node looks again.
  useEffect(() => {
    const look = () => {
      if (document.visibilityState === "visible") void checkBrowser(client).catch(() => {});
    };
    addEventListener("focus", look);
    document.addEventListener("visibilitychange", look);
    return () => {
      removeEventListener("focus", look);
      document.removeEventListener("visibilitychange", look);
    };
  }, [client]);
  const downloading = browser?.state === BrowserState.DOWNLOADING;
  const masked = useMasking();
  return (
    <Empty>
      <EmptyHeader>
        <EmptyTitle>{t("browser.missing")}</EmptyTitle>
        <EmptyDescription>
          {downloading
            ? t("browser.downloading")
            : privateText(error || browser?.error || "", masked) || t("browser.missingHint")}
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent className="flex-row flex-wrap justify-center">
        <Button
          disabled={downloading}
          onClick={() => {
            setError("");
            downloadBrowser(client).catch((e: unknown) =>
              setError(e instanceof Error ? e.message : String(e)),
            );
          }}
        >
          {downloading && <Spinner data-icon="inline-start" />}
          {t("browser.download")}
        </Button>
        <Button variant="outline" onClick={frame}>
          {t("browser.showHere")}
        </Button>
        {newTab && (
          <Button
            variant="outline"
            nativeButton={false}
            render={<a href={url} target="_blank" rel="noreferrer" />}
          >
            {t("browser.newTab")}
          </Button>
        )}
      </EmptyContent>
    </Empty>
  );
}
