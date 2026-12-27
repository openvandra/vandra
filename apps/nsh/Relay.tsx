import "./src/runtime/message-channel.ts";
import { generateKeypair, importKeypair } from "@openvandra/keywire";
import { dialRelay } from "@openvandra/keywire/dial";
import { mount, Storage, Text } from "nsh";
import fixture from "./.nsh/relay.json";
import { check } from "./src/crypto.ts";

const bytes = (hex: string) => Uint8Array.from(hex.match(/../g)!, (v) => Number.parseInt(v, 16));
async function run() {
  const keypair = await importKeypair(
    new Uint8Array([...bytes("302e020100300506032b656e04220420"), ...bytes(fixture.privateKey)]),
    bytes(fixture.publicKey),
  );
  const options = {
    network: bytes(fixture.network),
    keypair,
    credentials: fixture.records.map(bytes),
    signal: AbortSignal.timeout(5000),
  };
  const connection = await dialRelay(fixture.url, options);
  await Storage.setItem("handshake", "pass");
  try {
    await connection.probe(2000);
    const status = `${fixture.url.replace("ws:", "http:")}registered`;
    let registered = 0;
    for (let i = 0; i < 50 && !registered; i++) {
      registered = (await (await fetch(status)).json()) as number;
      if (!registered) await new Promise((resolve) => setTimeout(resolve, 20));
    }
    check(registered === 1, "relay did not admit the identity");
    const stranger = await dialRelay(fixture.url, {
      ...options,
      keypair: await generateKeypair(),
      signal: AbortSignal.timeout(5000),
    });
    try {
      await Promise.race([
        stranger.closed,
        new Promise((_, reject) =>
          setTimeout(() => reject(new Error("identity rejection timed out")), 5000),
        ),
      ]);
    } finally {
      stranger.close();
    }
    const cancelled = new AbortController();
    cancelled.abort();
    let rejected = false;
    try {
      const c = await dialRelay(fixture.url, { ...options, signal: cancelled.signal });
      c.close();
    } catch {
      rejected = true;
    }
    check(rejected, "relay ignored cancellation");
  } finally {
    connection.close();
  }
}
mount(() => <Text>Local relay probe</Text>);
void run().then(
  () => Storage.setItem("relay", "pass"),
  (error) => Storage.setItem("relay", String(error)),
);
