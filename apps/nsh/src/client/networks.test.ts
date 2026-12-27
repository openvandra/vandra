import { expect, test } from "nsh/test";
import { readNetworks, SavedNetworks } from "./networks.ts";

test("saved selection survives reopening and a failed write never switches identities", async () => {
  let value: string | null = null;
  let fail = false;
  const storage = {
    read: async () => value,
    write: async (next: string) => {
      if (fail) throw new Error("disk full");
      value = next;
    },
  };
  const catalog = new SavedNetworks(storage);
  await catalog.load();
  const account = await catalog.add();
  await catalog.rename(account, "Synthetic second Network");
  await catalog.select("primary");
  const reopened = new SavedNetworks(storage);
  await reopened.load();
  expect(reopened.value.selected).toBe("primary");
  expect(reopened.value.networks[1].name).toBe("Synthetic second Network");
  fail = true;
  let failure = "";
  try {
    await reopened.select(account);
  } catch (cause) {
    failure = String(cause);
  }
  expect(failure).toContain("disk full");
  expect(reopened.value.selected).toBe("primary");
  fail = false;
  for (let n = 2; n < 8; n++) await reopened.add();
  try {
    await reopened.add();
  } catch (cause) {
    failure = String(cause);
  }
  expect(failure).toContain("eight Networks");
  expect(reopened.value.networks.length).toBe(8);
});
test("catalog cannot address foreign accounts or accept ambiguous or oversized state", () => {
  for (const value of [
    "x".repeat(4097),
    JSON.stringify({ selected: "other-app", networks: [{ account: "other-app", name: "Other" }] }),
    JSON.stringify({
      selected: "primary",
      networks: [
        { account: "primary", name: "A" },
        { account: "primary", name: "B" },
      ],
    }),
    JSON.stringify({
      selected: "primary",
      networks: [{ account: "primary", name: "x".repeat(129) }],
    }),
  ])
    expect(() => readNetworks(value)).toThrow();
});
