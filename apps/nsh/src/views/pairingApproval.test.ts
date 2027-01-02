import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type NodeRow, type Pairing, PairingSchema, scopedId } from "@vandra/app";
import { expect, test } from "nsh/test";
import { languagePreference } from "../language.ts";
import { expiryDelayMs, nextLivePairing, pairingHeading } from "./pairingApproval.ts";

const row = (
  nodeKey: string,
  nodeName: string,
  fields: MessageInitShape<typeof PairingSchema>,
): NodeRow<Pairing> => {
  const pairing = create(PairingSchema, fields);
  return {
    id: scopedId(nodeKey, pairing.id),
    node: { key: nodeKey, name: nodeName },
    row: pairing,
  };
};

test("nextLivePairing skips expired requests and picks the earliest started request across nodes", () => {
  const now = 10_000;
  const expired = row("node-a", "Office", {
    id: "p0",
    startedMs: 1_000n,
    expiresMs: 9_999n,
    code: "111111",
  });
  const later = row("node-a", "Office", {
    id: "p2",
    startedMs: 5_000n,
    expiresMs: 60_000n,
    code: "222222",
  });
  const earliest = row("node-b", "Home", {
    id: "p1",
    startedMs: 3_000n,
    expiresMs: 60_000n,
    code: "333333",
  });

  expect(nextLivePairing([expired, later, earliest], now)?.id).toBe(earliest.id);
  expect(nextLivePairing([expired], now)).toBeUndefined();
});

test("pairingHeading names the requester and includes the target machine in multi-machine networks", () => {
  const previous = languagePreference();
  try {
    languagePreference.set("en");
    const device = create(PairingSchema, { id: "d1", name: "Vandra NSH", node: false });
    const machine = create(PairingSchema, { id: "n1", name: "Build box", node: true });
    const unnamed = create(PairingSchema, { id: "d2", name: "", node: false });

    expect(pairingHeading(device)).toBe("A device asks to pair: Vandra NSH");
    expect(pairingHeading(device, "Home Mac")).toBe("A device asks to pair: Vandra NSH · Home Mac");
    expect(pairingHeading(machine, "Office Mac")).toBe(
      "A Node asks to join: Build box · Office Mac",
    );
    expect(pairingHeading(unnamed)).toBe("A device asks to pair");
  } finally {
    languagePreference.set(previous);
  }
});

test("expiryDelayMs returns remaining milliseconds clamped for setTimeout and undefined once expired", () => {
  expect(expiryDelayMs(10_000n, 10_000)).toBeUndefined();
  expect(expiryDelayMs(9_500n, 10_000)).toBeUndefined();
  expect(expiryDelayMs(15_250n, 10_000)).toBe(5_250);
  expect(expiryDelayMs(BigInt(10_000) + 9_000_000_000n, 10_000)).toBe(2_147_483_647);
});
