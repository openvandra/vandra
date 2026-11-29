import { useEffect, useState } from "react";

// letInFor is how long a device just let in stays on its scene, so its
// umbrella opens before what it was let into comes.
const letInFor = 1400;

// useLetIn is true for a moment once a device is let in. The moment ends
// when its timer fires, not when the clock says so: a timer may fire a
// little early, and nothing would look at the clock again.
export function useLetIn(allowed: boolean): boolean {
  const [over, setOver] = useState(false);
  useEffect(() => {
    if (!allowed) return;
    const timer = setTimeout(() => setOver(true), letInFor);
    return () => clearTimeout(timer);
  }, [allowed]);
  return allowed && !over;
}
