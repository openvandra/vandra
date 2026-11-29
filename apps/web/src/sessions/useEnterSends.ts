import { useSyncExternalStore } from "react";
import { enterSends } from "../shared/enterKey.ts";

// useEnterSends says whether Enter sends, on touch screens, whose keyboards
// have no Shift+Enter; otherwise it adds a line there.
export const useEnterSends = () =>
  useSyncExternalStore(enterSends.subscribe, () => enterSends.sends);
