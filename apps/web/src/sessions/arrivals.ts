import type { Device } from "@vandra/app";

// An arrival is a machine or a device that joined while the devices step
// was open.
export type Arrival = { key: string; name: string; machine: boolean; os?: string };

// present lists what can reach this Node now: the other machines in its
// Network, and the devices paired to it. A machine's own app is one of the
// devices; it is shown as its machine, so it is left out.
export function present(machines: { key: string; name: string }[], devices: Device[]): Arrival[] {
  return [
    ...machines.map((m) => ({ key: m.key, name: m.name, machine: true })),
    ...devices
      .filter((d) => !d.app)
      .map((d) => ({ key: d.key, name: d.name || d.key.slice(0, 12), machine: false, os: d.os })),
  ];
}

// arrived is what is in now but was not in known; with nothing known yet,
// everything there is was there before the step opened.
export function arrived(known: Set<string> | undefined, now: Arrival[]): Arrival[] {
  return known ? now.filter((a) => !known.has(a.key)) : [];
}
