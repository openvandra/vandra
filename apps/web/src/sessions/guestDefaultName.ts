import { validName } from "@openvandra/keywire";

// randomGuestName sets a guest apart until they give a name: "Guest" and
// four hex digits from random.
export function randomGuestName(random: Uint8Array): string {
  const tag = Array.from(random.subarray(0, 2), (b) => b.toString(16).padStart(2, "0")).join("");
  return `Guest ${tag.toUpperCase()}`;
}

// savedGuestName is the name the guest gave another share in this
// browser, if any can be shown.
export function savedGuestName(saved: readonly string[]): string | undefined {
  return saved.find(validName);
}
