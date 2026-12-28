// maxChosen is as many models as a provider offers through a dialect, as
// the Node allows.
export const maxChosen = 128;

// Chosen are the models offered through each dialect, by dialect.
export type Chosen = Record<string, string[]>;

// ListedModel is a model a provider offers or could, with the dialects it
// can be offered through: those that list it or offer it, or for one only
// typed in, all.
export type ListedModel = { id: string; dialects: string[] };

// Listed are the models listed for each dialect.
export type Listed = Record<string, readonly string[]>;

const of = (chosen: Chosen, d: string) => chosen[d] ?? [];

// listedModels are the models chosen and those the provider lists, the
// chosen first, each once. served are the dialects the provider is used
// through.
export function listedModels(
  list: Listed | undefined,
  chosen: Chosen,
  served: string[],
): ListedModel[] {
  const through = new Map<string, string[]>();
  for (const d of served)
    for (const id of list?.[d] ?? []) through.set(id, [...(through.get(id) ?? []), d]);
  const picked = [...new Set(served.flatMap((d) => of(chosen, d)))];
  const listed = [...through.keys()].toSorted().filter((id) => !picked.includes(id));
  return [...picked, ...listed].map((id) => ({
    id,
    dialects: through.has(id)
      ? served.filter((d) => through.get(id)?.includes(d) || of(chosen, d).includes(id))
      : served,
  }));
}

// matching keeps the models whose id has every word of filter.
export function matching(models: ListedModel[], filter: string): ListedModel[] {
  const words = filter.toLowerCase().split(/\s+/).filter(Boolean);
  return models.filter((m) => words.every((w) => m.id.toLowerCase().includes(w)));
}

// toggled is chosen with id offered through d, or no longer; past
// maxChosen, unchanged.
export function toggled(chosen: Chosen, d: string, id: string): Chosen {
  const now = of(chosen, d);
  if (now.includes(id)) return { ...chosen, [d]: now.filter((m) => m !== id) };
  return now.length < maxChosen ? { ...chosen, [d]: [...now, id] } : chosen;
}

// isModelPicked reports whether model is selected in any of its dialects.
export function isModelPicked(chosen: Chosen, model: ListedModel): boolean {
  return model.dialects.some((d) => of(chosen, d).includes(model.id));
}

// toggleModel toggles model across all dialects that can serve it.
export function toggleModel(chosen: Chosen, model: ListedModel, on?: boolean): Chosen {
  const targetOn = on ?? !isModelPicked(chosen, model);
  let next = chosen;
  for (const d of model.dialects) {
    const has = of(next, d).includes(model.id);
    if (targetOn && !has) next = toggled(next, d, model.id);
    if (!targetOn && has) next = toggled(next, d, model.id);
  }
  return next;
}

// pickAllModels selects or unselects every model in list across its dialects.
export function pickAllModels(chosen: Chosen, models: readonly ListedModel[], on: boolean): Chosen {
  let next = chosen;
  const dialects = [...new Set(models.flatMap((m) => m.dialects))];
  for (const d of dialects) {
    const ids = models.filter((m) => m.dialects.includes(d)).map((m) => m.id);
    next = choseAll(next, d, ids, on);
  }
  return next;
}

// addCustomModelIds parses comma- or newline-separated model ids and selects
// them across all served dialects.
export function addCustomModelIds(chosen: Chosen, raw: string, served: string[]): Chosen {
  const ids = raw
    .split(/[,\n]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  let next = chosen;
  for (const id of ids) {
    for (const d of served) {
      if (!of(next, d).includes(id)) next = toggled(next, d, id);
    }
  }
  return next;
}

// allChosen says whether ids, as through d, count as all chosen: each is,
// or as many as the Node allows are, some of them.
export function allChosen(chosen: Chosen, d: string, ids: string[]): boolean {
  const now = of(chosen, d);
  if (ids.length === 0) return false;
  return (
    ids.every((id) => now.includes(id)) ||
    (now.length >= maxChosen && ids.some((id) => now.includes(id)))
  );
}

// choseAll is chosen with ids offered through d, in order and up to
// maxChosen, or with none of them.
export function choseAll(chosen: Chosen, d: string, ids: string[], on: boolean): Chosen {
  const now = of(chosen, d);
  if (!on) return { ...chosen, [d]: now.filter((m) => !ids.includes(m)) };
  const added = ids.filter((id) => !now.includes(id)).slice(0, maxChosen - now.length);
  return { ...chosen, [d]: [...now, ...added] };
}

// chosenFor keeps of chosen only the dialects served, without empty ones:
// models of a dialect no longer used go with it.
export function chosenFor(chosen: Chosen, served: string[]): Chosen {
  return Object.fromEntries(
    served.flatMap((d) => (of(chosen, d).length > 0 ? [[d, of(chosen, d)]] : [])),
  );
}
