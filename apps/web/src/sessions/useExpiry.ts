import { useEffect, useState } from "react";

// useExpiry renders again when a Node deadline passes, even without a row change.
export function useExpiry(expiresMs: bigint | undefined) {
  const [, rerender] = useState(0);
  useEffect(() => {
    if (expiresMs === undefined) return;
    const delay = Number(expiresMs) - Date.now();
    if (delay < 0) return;
    const timer = setTimeout(() => rerender((n) => n + 1), Math.min(delay + 1, 2_147_483_647));
    return () => clearTimeout(timer);
  }, [expiresMs]);
}
