import type { TurnVia } from "@vandra/app";
import { createContext } from "react";
import type { ViaName } from "./turnVia.ts";

// NameVia names where a turn of the conversation shown sent its model
// requests; outside one, as for a guest, nothing.
export const NameVia = createContext<(via: TurnVia | undefined) => ViaName | undefined>(
  () => undefined,
);
