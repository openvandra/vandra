import { create } from "@bufbuild/protobuf";
import {
  BaseMode,
  type CatalogProvider,
  type CatalogTarget,
  type ManualTarget,
  type PriceReference,
  type Provider,
  type ProviderProblem,
  type ProviderTarget,
  ProviderTargetSchema,
} from "@vandra/app";

// TargetDraft is an endpoint's target as its form holds it. dialects,
// undefined, are those the target serves that some agent speaks.
export type TargetDraft =
  | {
      kind: "catalog";
      provider: string;
      site: string;
      region: string;
      endpoints: Record<string, string>;
      variables: Record<string, string>;
      dialects?: string[];
    }
  | {
      kind: "manual";
      baseUrl: string;
      mode: BaseMode;
      // bases, of dialects served elsewhere, are kept as they are.
      bases?: ManualTarget["bases"];
      // priceReference, unset, leaves what it is used for not priced.
      priceReference?: PriceReference;
      dialects?: string[];
    };

// draftOf is provider's target, or a new one: the catalogued provider
// catalog, else a relay.
export function draftOf(provider: Provider | undefined, catalog?: string): TargetDraft {
  const target = provider?.target?.target;
  const dialects = provider ? { dialects: provider.dialects } : {};
  if (target?.case === "catalog") {
    const c = target.value;
    return {
      kind: "catalog",
      provider: c.provider,
      site: c.site,
      region: c.region,
      endpoints: { ...c.endpoints },
      variables: { ...c.variables },
      ...dialects,
    };
  }
  if (target?.case === "manual")
    return {
      kind: "manual",
      baseUrl: target.value.baseUrl,
      mode: target.value.mode,
      bases: target.value.bases,
      ...(target.value.priceReference ? { priceReference: target.value.priceReference } : {}),
      ...dialects,
    };
  if (catalog)
    return {
      kind: "catalog",
      provider: catalog,
      site: "",
      region: "",
      endpoints: {},
      variables: {},
    };
  return { kind: "manual", baseUrl: "", mode: BaseMode.CHECKED };
}

// fromCatalogTarget is the draft of a catalog target, as one offered for
// an official URL typed as a relay's.
export const fromCatalogTarget = (c: CatalogTarget): TargetDraft => ({
  kind: "catalog",
  provider: c.provider,
  site: c.site,
  region: c.region,
  endpoints: { ...c.endpoints },
  variables: { ...c.variables },
});

// targetOf is draft as the Node takes it, without empty values.
export function targetOf(draft: TargetDraft): ProviderTarget {
  const kept = (m: Record<string, string>) =>
    Object.fromEntries(Object.entries(m).filter(([, v]) => v.trim() !== ""));
  if (draft.kind === "manual")
    return create(ProviderTargetSchema, {
      target: {
        case: "manual",
        value: {
          baseUrl: draft.baseUrl.trim(),
          mode: draft.mode,
          bases: draft.bases ?? {},
          ...(draft.priceReference ? { priceReference: draft.priceReference } : {}),
        },
      },
    });
  return create(ProviderTargetSchema, {
    target: {
      case: "catalog",
      value: {
        provider: draft.provider,
        site: draft.site,
        region: draft.region,
        endpoints: kept(draft.endpoints),
        variables: Object.fromEntries(
          Object.entries(kept(draft.variables)).map(([k, v]) => [k, v.trim()]),
        ),
      },
    },
  });
}

// offeredDialects are the dialects a draft can be used through, of
// wanted: a relay any; a catalogued provider those its site, or any of its
// sites, serves.
export function offeredDialects(
  draft: TargetDraft,
  catalog: CatalogProvider | undefined,
  wanted: string[],
): string[] {
  if (draft.kind === "manual") return wanted;
  // A provider the catalog here does not offer keeps what it has.
  if (!catalog) return draft.dialects ?? [];
  const sites = catalog.sites.filter((s) => draft.site === "" || s.key === draft.site);
  const served = new Set(sites.flatMap((s) => s.endpoints.flatMap((e) => e.dialects)));
  return wanted.filter((d) => served.has(d));
}

// dialectsOf are the dialects a draft is used through.
export const dialectsOf = (
  draft: TargetDraft,
  catalog: CatalogProvider | undefined,
  wanted: string[],
): string[] => {
  const offered = offeredDialects(draft, catalog, wanted);
  return draft.dialects ? offered.filter((d) => draft.dialects!.includes(d)) : offered;
};

// Choice is something the Node needs chosen or given before a target
// resolves, as its problems say.
export type Choice =
  | { kind: "site"; candidates: string[] }
  | { kind: "region"; candidates: string[] }
  | { kind: "endpoint"; dialect: string; candidates: string[] }
  | { kind: "variable"; name: string }
  | { kind: "catalog"; target: CatalogTarget }
  | { kind: "message"; text: string };

// choicesOf turns what keeps a target from resolving into what to choose,
// each once; what cannot be chosen is said as it is.
export function choicesOf(problems: ProviderProblem[]): Choice[] {
  const out: Choice[] = [];
  const seen = new Set<string>();
  const add = (key: string, c: Choice) => {
    if (seen.has(key)) return;
    seen.add(key);
    out.push(c);
  };
  for (const p of problems) {
    if (p.code === "ambiguous_target" && p.reason === "site_choice")
      add("site", { kind: "site", candidates: p.candidates });
    else if (p.code === "ambiguous_target" && p.reason === "endpoint_choice")
      add(`endpoint ${p.dialect}`, {
        kind: "endpoint",
        dialect: p.dialect,
        candidates: p.candidates,
      });
    else if (p.code === "dialect_not_served" && p.endpoint && p.dialect)
      // Served only at a plan's base, which bills apart: it is named, or not used.
      add(`endpoint ${p.dialect}`, {
        kind: "endpoint",
        dialect: p.dialect,
        candidates: [p.endpoint],
      });
    else if (
      (p.code === "missing_variable" && p.name === "region") ||
      p.code === "region_not_served"
    )
      add("region", { kind: "region", candidates: p.candidates });
    else if (p.code === "missing_variable")
      add(`variable ${p.name}`, { kind: "variable", name: p.name });
    else if (p.code === "official_endpoint" && p.matches[0])
      add("catalog", { kind: "catalog", target: p.matches[0] });
    else add(`message ${p.message}`, { kind: "message", text: p.message });
  }
  return out;
}

// loopbackHost is the host of a relay's URL, or of a base of its own, that
// names the machine it is used on, such as 127.0.0.1: kept on every
// machine, each reaches its own. Undefined for a catalogued provider or
// none.
export function loopbackHost(draft: TargetDraft): string | undefined {
  if (draft.kind !== "manual") return undefined;
  const urls = [draft.baseUrl, ...Object.values(draft.bases ?? {}).map((b) => b.baseUrl)];
  for (const raw of urls) {
    let host: string;
    try {
      host = new URL(raw.trim()).hostname;
    } catch {
      continue;
    }
    if (
      host === "localhost" ||
      host.endsWith(".localhost") ||
      host === "[::1]" ||
      /^127(\.\d{1,3}){3}$/.test(host)
    )
      return host;
  }
  return undefined;
}
