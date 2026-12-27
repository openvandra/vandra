import type { TurnVia } from "@vandra/app";
import { t } from "../../../web/src/shared/messages.ts";
import { maskText, placeholder } from "./maskText.ts";

// ViaMachine is a machine of the Network as this device knows it: its
// agents and providers by name, where it mirrors them.
export interface ViaMachine {
  node: string;
  name: string;
  agents?: readonly { id: string; name: string }[];
  providers?: readonly { id: string; name: string }[];
}

// ViaName says where a turn's model requests left from: short names only
// what differs from the conversation's own machine and agent; full names
// the machine, its agent and the provider it used.
export interface ViaName extends RouteLabels {
  masked: RouteLabels;
  parts: { kind: string; value: string; replacement: string }[];
}

interface RouteLabels {
  short: string;
  full: string;
}

// viaName names via for a conversation on machine here with agent, by
// the machines as they are known now; undefined where nothing differs.
export function viaName(
  via: TurnVia | undefined,
  here: { node: string; agent: string },
  machines: readonly ViaMachine[],
): ViaName | undefined {
  if (!via) return undefined;
  const otherMachine = via.node !== here.node;
  const otherAgent = via.agent !== here.agent;
  if (!otherMachine && !otherAgent) return undefined;
  const m = machines.find((m) => m.node === via.node);
  const machine = m?.name || via.exitName;
  const agent = m?.agents?.find((a) => a.id === via.agent)?.name || via.agent;
  const provider = via.provider ? m?.providers?.find((p) => p.id === via.provider)?.name : "";
  const unknown = t("turn.unknownMachine");
  const host = {
    kind: "machine",
    value: machine || unknown,
    replacement: machine ? placeholder : unknown,
  };
  const parts = [host, { kind: "agent", value: agent, replacement: agent }];
  if (provider) parts.push({ kind: "provider", value: provider, replacement: maskText(provider) });
  const names = (field: "value" | "replacement"): RouteLabels => ({
    short: [otherMachine ? host[field] : "", otherAgent ? agent : ""].filter(Boolean).join(" · "),
    full: parts
      .map((p) => p[field])
      .filter(Boolean)
      .join(" · "),
  });
  return { ...names("value"), masked: names("replacement"), parts };
}
