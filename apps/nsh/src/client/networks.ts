export interface SavedNetwork {
  account: string;
  name: string;
}
export interface NetworkCatalog {
  selected: string;
  networks: SavedNetwork[];
}
const LIMIT = 8;
const validAccount = (value: unknown): value is string =>
  typeof value === "string" && (value === "primary" || /^network-[0-9a-f]{32}$/.test(value));
export function readNetworks(value: string | null): NetworkCatalog {
  if (value === null)
    return { selected: "primary", networks: [{ account: "primary", name: "Network" }] };
  if (value.length > 4096) throw new Error("Saved Networks exceed the limit");
  const parsed = JSON.parse(value) as NetworkCatalog;
  if (
    !parsed ||
    !validAccount(parsed.selected) ||
    !Array.isArray(parsed.networks) ||
    !parsed.networks.length ||
    parsed.networks.length > LIMIT ||
    parsed.networks.some(
      (n) =>
        !n ||
        !validAccount(n.account) ||
        typeof n.name !== "string" ||
        new TextEncoder().encode(n.name).length > 128 ||
        Array.from(n.name).some((c) => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127),
    ) ||
    new Set(parsed.networks.map((n) => n.account)).size !== parsed.networks.length ||
    !parsed.networks.some((n) => n.account === parsed.selected)
  )
    throw new Error("Invalid saved Networks");
  return {
    selected: parsed.selected,
    networks: parsed.networks.map(({ account, name }) => ({ account, name })),
  };
}
/** Only chooser labels and opaque account names; identities stay behind DeviceStore. */
export class SavedNetworks {
  value: NetworkCatalog = readNetworks(null);
  #busy = false;
  constructor(
    private readonly storage: {
      read(): Promise<string | null>;
      write(value: string): Promise<void>;
    },
  ) {}
  async load() {
    this.value = readNetworks(await this.storage.read());
  }
  async #commit(next: NetworkCatalog) {
    if (this.#busy) throw new Error("Network selection is busy");
    this.#busy = true;
    try {
      const value = readNetworks(JSON.stringify(next));
      await this.storage.write(JSON.stringify(value));
      this.value = value;
    } finally {
      this.#busy = false;
    }
  }
  async select(account: string) {
    await this.#commit({ ...this.value, selected: account });
  }
  async add() {
    if (this.value.networks.length >= LIMIT)
      throw new Error("At most eight Networks can be saved. Forget a pairing to reuse its slot.");
    const account = `network-${Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("")}`;
    await this.#commit({
      selected: account,
      networks: [...this.value.networks, { account, name: "New Network" }],
    });
    return account;
  }
  async rename(account: string, name: string) {
    if (!this.value.networks.some((n) => n.account === account))
      throw new Error("Unknown saved Network");
    if (this.value.networks.find((n) => n.account === account)?.name === name) return;
    await this.#commit({
      ...this.value,
      networks: this.value.networks.map((n) => (n.account === account ? { ...n, name } : n)),
    });
  }
}
