import type { Remote } from "@bowl42/keywire/state";
import { DEVICES, decodeDevice } from "@vandra/app";
import { useEffect, useMemo, useState } from "react";
import { useCollection } from "../node/hooks.ts";
import { ownTemporary } from "./temporary.ts";
import { useExpiry } from "./useExpiry.ts";

// useMinute is the time now, updated every minute, for times left.
export function useMinute(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, []);
  return now;
}

// useOwnTemporary is this device's row on client's Node while it is let in
// for a while only, as of now.
export function useOwnTemporary(client: Remote, ownKey: string, now: number) {
  const rows = useCollection(client, DEVICES);
  const temporary = useMemo(
    () =>
      ownTemporary(
        (rows ?? []).map((r) => decodeDevice(r.data)),
        ownKey,
        now,
      ),
    [rows, ownKey, now],
  );
  useExpiry(temporary?.expiresMs);
  return temporary;
}
