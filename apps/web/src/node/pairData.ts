import { MAX_PAIR_DATA } from "@openvandra/keywire";

export function encodePairData(data: {
  os?: string;
  password?: string;
  admission?: string;
  evidence?: string;
}): Uint8Array<ArrayBuffer> {
  const encoded = new TextEncoder().encode(
    JSON.stringify({
      ...(data.os && { os: data.os }),
      ...(data.password && { password: data.password }),
      ...(data.admission && { admission: data.admission, evidence: data.evidence }),
    }),
  );
  if (encoded.length > MAX_PAIR_DATA) throw new Error("Pairing data exceeds 1024 bytes");
  return encoded;
}
