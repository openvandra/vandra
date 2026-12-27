import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { API } from "@vandra/app";
import { NativeBridges } from "./client/bridges.ts";
import { answering } from "./fixture-remote.ts";

const EnginesSchema = API.bridgeEngines.output;
const OpenBridgeSchema = API.bridgeOpen.input;
const BridgeOpenedSchema = API.bridgeOpen.output;

export function bridgeFixture() {
  let lose = true;
  let reject = false;
  const kept = new Map<string, string>();
  const opened: string[] = [];
  const engineRemote = {
    ...answering(async () =>
      toBinary(
        EnginesSchema,
        create(EnginesSchema, {
          engines: [
            {
              agent: "fake",
              name: "Synthetic agent",
              models: [{ id: "synthetic-model" }],
              providers: [
                { id: "local-provider", name: "Synthetic provider", models: ["synthetic-model"] },
              ],
            },
          ],
        }),
      ),
    ),
  } as unknown as Remote;
  const target = {
    ...answering(async (name, data) => {
      if (name !== "bridge.open") throw new Error("Unexpected fixture request");
      const ask = fromBinary(OpenBridgeSchema, data);
      const key = JSON.stringify([ask.node, ask.engine, ask.engineProvider]);
      opened.push(key);
      if (reject) throw new Failure("refused", "Synthetic refusal");
      if (!kept.has(key)) kept.set(key, `synthetic-bridge-${kept.size + 1}`);
      if (lose) {
        lose = false;
        throw new Error("Synthetic lost response");
      }
      return toBinary(BridgeOpenedSchema, create(BridgeOpenedSchema, { provider: kept.get(key) }));
    }),
  } as unknown as Remote;
  const client = new NativeBridges();
  client.attach(target, async () => [
    { id: "synthetic-node-resource", name: "Synthetic Node", remote: engineRemote },
  ]);
  return {
    client,
    opened,
    kept,
    refuse: () => {
      reject = true;
    },
  };
}
