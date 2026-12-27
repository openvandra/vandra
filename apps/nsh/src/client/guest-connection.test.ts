import { create } from "@bufbuild/protobuf";
import { generateKeypair, type Roster } from "@openvandra/keywire";
import { ReachSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { dialShare } from "./guest-connection.ts";
import { OpenSharedInvite } from "./open-shared.ts";

test("malformed guest tokens are refused before a connection is attempted", async () => {
  const identity = {
    keypair: await generateKeypair(),
    network: new Uint8Array(32),
    roster: {} as Roster,
  };
  await expect(
    dialShare(
      identity,
      identity.roster,
      create(ReachSchema, {
        network: identity.network,
        nodeKey: new Uint8Array(32),
        endpoints: ["ws://127.0.0.1:1/ws"],
      }),
      new Uint8Array([0]),
      new AbortController().signal,
    ),
  ).rejects.toThrow("refused");
  expect(() => new OpenSharedInvite("not-a-token")).toThrow();
  expect(() => new OpenSharedInvite("a".repeat(16385))).toThrow("16 KiB");
});
