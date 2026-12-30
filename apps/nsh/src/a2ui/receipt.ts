import { encode, newId } from "@vandra/app";

// Mirrored history and remote queues carry only the wire receipt. Local
// sends and persisted writes must use their explicit cardReply flag.
export function isCardReceipt(id?: string): id is `ui${string}` {
  return id?.startsWith("ui") === true;
}

// A display hint in the optional sentId, never used for authorization.
// Leave 88 random bits per write. No tracking text in the user's message.
export function cardPrefix(cardKey: string) {
  let tag = 0;
  for (let i = 0; i < cardKey.length; i++) tag = (Math.imul(tag, 31) + cardKey.charCodeAt(i)) >>> 0;
  return `ui${encode(Uint8Array.of(tag >>> 24, tag >>> 16, tag >>> 8, tag)).slice(0, 6)}`;
}
export function receipt(cardKey: string) {
  const prefix = cardPrefix(cardKey);
  return prefix + newId().slice(prefix.length);
}
