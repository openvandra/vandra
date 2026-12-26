import type { Remote } from "@openvandra/keywire/state";
import { DEVICES, type Device, decodeDevice } from "@vandra/app";
import { useEffect, useState } from "react";
import { streamsOf } from "../node/streams.ts";

// maxShown bounds the arrivals kept.
const maxShown = 8;

// Initial synchronization is a baseline, never a pairing success. Later roster
// additions are the authority; answering an approval alone is not success.
// With stay, arrivals are kept while active, the latest few; else each is
// shown for a moment.
export function useDeviceArrivals(client: Remote, active = true, stay = false): Device[] {
  const [arrivals, setArrivals] = useState<Device[]>([]);
  useEffect(() => {
    if (!active) {
      setArrivals([]);
      return;
    }
    let known: Set<string> | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const mirror = streamsOf(client).mirror(DEVICES, () => {
      if (!mirror.synced) return;
      const devices = [...mirror.rows()].map((r) => decodeDevice(r.data));
      const added = known ? devices.filter((d) => !known!.has(d.key)) : [];
      known = new Set(devices.map((d) => d.key));
      if (!added.length) return;
      if (stay) {
        setArrivals((was) => [...was, ...added].slice(-maxShown));
        return;
      }
      clearTimeout(timer);
      setArrivals(added);
      timer = setTimeout(() => setArrivals([]), 850);
    });
    return () => {
      mirror.close();
      clearTimeout(timer);
    };
  }, [client, active, stay]);
  return arrivals;
}
