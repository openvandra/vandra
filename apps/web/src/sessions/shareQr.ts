import { encode } from "uqr";
export function shareQrAvailable(link: string): boolean {
  if (!link) return false;
  try {
    encode(link, { ecc: "M", border: 0, boostEcc: false });
    return true;
  } catch {
    return false;
  }
}
