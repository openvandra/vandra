import { Globe02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { createContext, useContext, useEffect, useState } from "react";
import type { FaviconCache } from "./faviconCache.ts";

export const FaviconsContext = createContext<FaviconCache | null>(null);

// SiteIcon is a site's own icon, as the Node keeps it; a globe until it is
// read, and where there is none.
export function SiteIcon({ host }: { host: string }) {
  const cache = useContext(FaviconsContext);
  const [icon, setIcon] = useState<{ host: string; src: string | undefined }>();
  useEffect(() => {
    if (!cache) return;
    let live = true;
    void cache.icon(host).then((src) => {
      if (live) setIcon({ host, src });
    });
    return () => {
      live = false;
    };
  }, [cache, host]);
  const src = icon?.host === host ? icon.src : undefined;
  return src ? <img src={src} alt="" /> : <HugeiconsIcon icon={Globe02Icon} strokeWidth={2} />;
}
