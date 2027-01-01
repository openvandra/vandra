import { create, toBinary } from "@bufbuild/protobuf";
import { MAX_RELAYS } from "@openvandra/keywire";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { AdmissionSettingsSchema, LanSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { NetworkSettingsClient } from "./network-settings.ts";

test("management keeps one page mirror and closes it on disconnect", () => {
  let active = 0;
  let peak = 0;
  const remote = {
    mirror: () => {
      active++;
      peak = Math.max(peak, active);
      return {
        rows: () => [],
        close: () => {
          active--;
        },
      };
    },
  } as unknown as Remote;
  const client = new NetworkSettingsClient();
  client.attach(remote, "synthetic-node");
  client.select("lan");
  client.select("https");
  client.select("password");
  expect(peak).toBe(1);
  client.attach(undefined);
  expect(active).toBe(0);
});

test("a delayed query cannot overwrite a different Node and requests remain bounded", async () => {
  let answer!: (value: Uint8Array) => void;
  const remote = {
    ...answering(
      () =>
        new Promise<Uint8Array>((resolve) => {
          answer = resolve;
        }),
    ),
  } as unknown as Remote;
  const client = new NetworkSettingsClient();
  client.attach(remote, "first");
  const saved = client.lan(true);
  await expect(client.lan(false)).rejects.toThrow("Wait for the current Node request");
  client.attach(undefined);
  answer(toBinary(LanSchema, create(LanSchema, { enabled: true })));
  await saved;
  expect(client.snapshot.lan).toBe(undefined);
  expect(client.snapshot.pending).toBe(false);
});

test("busy Nodes require explicit confirmation and a failed override stays visible", async () => {
  const client = new NetworkSettingsClient();
  for (const code of ["running", "installing"]) {
    client.attach(
      answering(async () => {
        throw new Failure(code, "Synthetic busy Node");
      }) as unknown as Remote,
      "synthetic",
    );
    await expect(client.installUpdate(false)).rejects.toThrow("Synthetic busy Node");
    expect(client.snapshot.running).toBe(true);
    expect(client.snapshot.error).toBe("");
    client.dismissRunning();
    expect(client.snapshot.running).toBe(false);
    await expect(client.installUpdate(true)).rejects.toThrow("Synthetic busy Node");
    expect(client.snapshot.running).toBe(false);
    expect(client.snapshot.error).toContain("Synthetic busy Node");
  }
  client.attach(
    {
      ...answering(async () => {
        throw new Failure("unavailable", "Synthetic unavailable");
      }),
    } as unknown as Remote,
    "synthetic",
  );
  await expect(client.installUpdate(false)).rejects.toThrow("Synthetic unavailable");
  expect(client.snapshot.running).toBe(false);
});

test("relay updates reject excess destinations before submitting a command", async () => {
  const client = new NetworkSettingsClient();
  let calls = 0;
  client.attach(
    {
      ...answering(async () => {
        calls++;
        return new Uint8Array();
      }),
    } as unknown as Remote,
    "synthetic",
  );
  await expect(
    client.relays(Array.from({ length: MAX_RELAYS + 1 }, (_, i) => `ws://127.0.0.1:${20000 + i}`)),
  ).rejects.toThrow(`at most ${MAX_RELAYS} relays`);
  expect(calls).toBe(0);
});

test("joining owns two mirrors and never substitutes a command's reply for mirrored state", async () => {
  let active = 0;
  const reply = create(AdmissionSettingsSchema, { id: "synthetic", enabled: true });
  const client = new NetworkSettingsClient();
  client.attach(
    {
      mirror: () => {
        active++;
        return {
          rows: () => [],
          close: () => {
            active--;
          },
        };
      },
      ...answering(async () => toBinary(AdmissionSettingsSchema, reply)),
    } as unknown as Remote,
    "synthetic",
  );
  client.select("joining");
  expect(active).toBe(2);
  const result = await client.configureJoining("synthetic", true, new Uint8Array(), {});
  expect(result.enabled).toBe(true);
  expect(client.snapshot.methods).toBe(undefined);
  client.select("lan");
  expect(active).toBe(1);
  client.attach(undefined);
  expect(active).toBe(0);
});

test("joining distinguishes lost replies from refusals and suppresses late success", async () => {
  const client = new NetworkSettingsClient();
  let calls = 0;
  client.attach({
    ...answering(async () => {
      calls++;
      throw new Error("closed");
    }),
  } as unknown as Remote);
  await expect(client.joiningPassword("synthetic")).rejects.toThrow("did not confirm");
  expect(calls).toBe(1);
  client.attach({
    ...answering(async () => {
      throw new Failure("invalid", "Synthetic refusal");
    }),
  } as unknown as Remote);
  await expect(client.joiningPassword("synthetic")).rejects.toThrow("Synthetic refusal");
  let answer!: (value: Uint8Array) => void;
  client.attach({
    ...answering(
      () =>
        new Promise<Uint8Array>((resolve) => {
          answer = resolve;
        }),
    ),
  } as unknown as Remote);
  const pending = client.configureJoining("synthetic", true, new Uint8Array(), {});
  await expect(client.joiningPassword("synthetic")).rejects.toThrow("Wait for the current");
  client.attach(undefined);
  answer(toBinary(AdmissionSettingsSchema, create(AdmissionSettingsSchema)));
  await expect(pending).rejects.toThrow("changed before the reply");
  expect(client.snapshot.methods).toBe(undefined);
});
