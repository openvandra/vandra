import { relayAddress } from "./invite.ts";

// pageRelay is the relay this build looks up Nodes at before it is paired,
// set as VITE_RELAY when it is built; undefined without one.
export const pageRelay: string | undefined = relayAddress(import.meta.env.VITE_RELAY ?? "");
