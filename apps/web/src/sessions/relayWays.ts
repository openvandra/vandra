// The ways a relay is added: deployed into the user's Cloudflare account,
// run on a server of their own, or an address they already have.
export type RelayWay = "cloudflare" | "server" | "address";

// SERVER_COMMAND runs a relay on a server; the Node's own binary is one.
export const SERVER_COMMAND = "vandra relay --listen :8443";

// relayWays are the ways open to this Node, the easiest first.
export function relayWays(cloudflare: boolean): RelayWay[] {
  return cloudflare ? ["cloudflare", "server", "address"] : ["server", "address"];
}

// addLayout says how adding a relay shows: the ways laid out on the page
// while the Network has no relay, behind one button once it has, and not
// at all when the list is full or fixed.
export function addLayout(listed: number, max: number, fixed: boolean): "ways" | "button" | "none" {
  if (fixed || listed >= max) return "none";
  return listed === 0 ? "ways" : "button";
}
