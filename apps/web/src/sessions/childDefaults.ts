import {
  type Agent,
  type ChildDefaults,
  type ChildDefaultsInit,
  type Model,
  type Provider,
  ProviderKind,
} from "@vandra/app";
import { choiceLabel } from "./choiceLabel.ts";
import { everyAgent, modelsWith } from "./providers.ts";

// What sessions agents start run, as a page edits it: the agent, and each
// agent's model and effort; each unset where empty.

export interface DefaultModel {
  provider: string;
  model: string;
}

export interface DefaultRow {
  model?: DefaultModel;
  effort: string;
}

export interface DefaultsForm {
  agent: string;
  rows: Record<string, DefaultRow>;
}

export function formOf(d: ChildDefaults | undefined): DefaultsForm {
  const rows: Record<string, DefaultRow> = {};
  for (const r of d?.agents ?? []) {
    rows[r.agent] = {
      ...(r.model ? { model: { provider: r.model.provider, model: r.model.model } } : {}),
      effort: r.effort,
    };
  }
  return { agent: d?.agent ?? "", rows };
}

const rowSet = (r: DefaultRow | undefined) => !!r && (r.model !== undefined || r.effort !== "");

// initOf is what a command sends of form: the rows that set anything.
export function initOf(form: DefaultsForm): ChildDefaultsInit {
  return {
    agent: form.agent,
    agents: Object.entries(form.rows)
      .filter(([, r]) => rowSet(r))
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([agent, r]) => ({ agent, ...(r.model ? { model: r.model } : {}), effort: r.effort })),
  };
}

const overrides = (form: DefaultsForm) =>
  form.agent !== "" || Object.values(form.rows).some(rowSet);

export const rowOf = (form: DefaultsForm, agent: string): DefaultRow =>
  form.rows[agent] ?? { effort: "" };

export const rowOverridden = (form: DefaultsForm, agent: string) => rowSet(form.rows[agent]);

export function withRow(form: DefaultsForm, agent: string, row: DefaultRow): DefaultsForm {
  const rows = { ...form.rows, [agent]: row };
  if (!rowSet(row)) delete rows[agent];
  return { ...form, rows };
}

// newest is the setting changed last of those the Nodes hold.
function newest(held: (ChildDefaults | undefined)[]): ChildDefaults | undefined {
  let best: ChildDefaults | undefined;
  for (const d of held) if (d && (!best || d.changedMs > best.changedMs)) best = d;
  return best;
}

// shared are the providers every Node may run through: a bridge or a local
// agent account is its Node's alone.
function sharedProviders(lists: Provider[][]): Provider[] {
  const seen = new Map<string, Provider>();
  for (const p of lists.flat())
    if (p.kind !== ProviderKind.BRIDGE && p.kind !== ProviderKind.AGENT_ACCOUNT && !seen.has(p.id))
      seen.set(p.id, p);
  return [...seen.values()];
}

export interface Level {
  value: string;
  label: string;
}

// levelsOf are the efforts a row of agent offers: a chosen model's own,
// none if it has none or is not listed, as another model's may not be
// its; with no model chosen, every one the agent's models have, which a
// session starting keeps only if its model has it.
export function levelsOf(agent: Agent, providers: Provider[], model?: DefaultModel): Level[] {
  const listed = (m: Model) => m.efforts.map((e) => ({ value: e.id, label: e.name || e.id }));
  if (model) {
    const chosen = modelsWith(
      agent,
      providers.find((p) => p.id === model.provider),
    ).find((m) => m.id === model.model);
    return chosen ? listed(chosen) : [];
  }
  const all = new Map<string, Level>();
  for (const m of agent.models)
    for (const l of listed(m)) if (!all.has(l.value)) all.set(l.value, l);
  return [...all.values()];
}

// withModel is row with model chosen, its effort kept only if that model
// offers it: a level hidden from the row is not to be kept in it.
export function withModel(
  agent: Agent,
  providers: Provider[],
  row: DefaultRow,
  model: DefaultModel,
): DefaultRow {
  const kept = levelsOf(agent, providers, model).some((l) => l.value === row.effort);
  return { model, effort: kept ? row.effort : "" };
}

function modelName(agent: Agent, providers: Provider[], model: DefaultModel): string {
  return choiceLabel(agent, providers, { ...model, effort: "" });
}

export function effectiveRow(project: DefaultsForm, network: DefaultsForm, agent: string) {
  const own = rowOf(project, agent);
  const net = rowOf(network, agent);
  const model = own.model ?? net.model;
  return {
    row: { ...(model ? { model } : {}), effort: own.effort || net.effort },
    modelOwn: own.model !== undefined,
    effortOwn: own.effort !== "",
  };
}

// FactParts are what the project page says a started session runs on:
// its agent (empty for the starter's), model and effort names (empty for
// Auto), whether the project sets nothing, and how many other agents'
// rows it sets.
export interface FactParts {
  agent: string;
  model: string;
  effort: string;
  network: boolean;
  custom: number;
}

export function factOf(
  project: DefaultsForm,
  network: DefaultsForm,
  agents: Agent[],
  providers: Provider[],
): FactParts {
  const agentId = project.agent || network.agent;
  const agent = agents.find((a) => a.id === agentId);
  const { row } = effectiveRow(project, network, agentId);
  const model = agent && row.model ? modelName(agent, providers, row.model) : "";
  const level =
    agent && row.effort
      ? levelsOf(agent, providers, row.model).find((l) => l.value === row.effort)
      : undefined;
  const custom = Object.keys(project.rows).filter(
    (id) => (id !== agentId || !agentId) && rowOverridden(project, id),
  ).length;
  return {
    agent: agentId ? agent?.name || agentId : "",
    model: agentId ? model : "",
    effort: agentId ? (level?.label ?? row.effort) : "",
    network: !overrides(project),
    custom,
  };
}

// networkChoices are, of every Node's models, the agents the Network
// runs, the providers they all may use and the Network's setting.
export function networkChoices(
  models: Iterable<{
    agents: Agent[];
    providers: Provider[];
    childDefaults?: ChildDefaults | undefined;
  }>,
) {
  const all = [...models];
  return {
    agents: everyAgent(all.map((m) => m.agents.filter((a) => !a.newWorkDisabled && !a.terminal))),
    providers: sharedProviders(all.map((m) => m.providers)),
    held: newest(all.map((m) => m.childDefaults)),
  };
}
