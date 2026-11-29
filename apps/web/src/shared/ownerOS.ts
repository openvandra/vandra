import type { Owner } from "@bowl42/keywire";

export function ownerOS(owner: Pick<Owner, "meta">): string {
  return new TextDecoder().decode(owner.meta);
}
