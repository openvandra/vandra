import { type Agent, BaseMode, type CatalogProvider, type ProviderResolution } from "@vandra/app";
import { Button } from "@/components/ui/button";
import { Field, FieldContent, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { referenceItems, referenceOf, referenceValue } from "./priceReference.ts";
import { agentNames, agentsOf } from "./providers.ts";
import {
  type Choice,
  choicesOf,
  fromCatalogTarget,
  offeredDialects,
  type TargetDraft,
} from "./providerTarget.ts";

// unset stands for no value in a Select, which needs one not empty.
const unset = "-";

// ProviderTargetFields edits where an endpoint is: a catalogued provider's
// site, region, endpoints and account values, or a relay's URL, and the
// dialects it is used through, as the Node's resolution of it asks.
export function ProviderTargetFields({
  agents,
  draft,
  catalog,
  wanted,
  dialects,
  resolution,
  catalogs,
  catalogName,
  onChange,
}: {
  agents: Agent[];
  draft: TargetDraft;
  catalog: CatalogProvider | undefined;
  wanted: string[];
  dialects: string[];
  resolution: ProviderResolution | undefined;
  // catalogs are the catalogued providers a relay can be priced as.
  catalogs: CatalogProvider[];
  catalogName: (id: string) => string;
  onChange: (draft: TargetDraft) => void;
}) {
  const modes = [
    { value: BaseMode.CHECKED, label: t("providers.mode.checked") },
    { value: BaseMode.ROOT, label: t("providers.mode.root") },
    { value: BaseMode.CORRECTED, label: t("providers.mode.corrected") },
    { value: BaseMode.EXACT, label: t("providers.mode.exact") },
  ];
  const choices = choicesOf(resolution?.problems ?? []);
  const offered = offeredDialects(draft, catalog, wanted);
  const resolved = (d: string) => resolution?.dialects.find((r) => r.dialect === d);
  // offeredMode is the reading of a relay's URL the Node says resolves it.
  const offeredMode =
    draft.kind === "manual" && resolution?.mode !== draft.mode
      ? modes.find((m) => m.value === resolution?.mode)
      : undefined;
  const toggle = (d: string, on: boolean) =>
    onChange({ ...draft, dialects: on ? [...dialects, d] : dialects.filter((x) => x !== d) });
  return (
    <>
      {draft.kind === "manual" ? (
        <>
          <Field orientation="responsive">
            <FieldLabel htmlFor="provider-url">{t("providers.baseUrl")}</FieldLabel>
            <Input
              id="provider-url"
              type="url"
              value={draft.baseUrl}
              placeholder="https://relay.example.com/v1"
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => onChange({ ...draft, baseUrl: e.target.value })}
            />
          </Field>
          <ChoiceField
            id="provider-mode"
            label={t("providers.mode")}
            value={String(draft.mode)}
            items={modes.map((m) => ({ value: String(m.value), label: m.label }))}
            onChange={(v) => onChange({ ...draft, mode: Number(v) as BaseMode })}
          />
          {offeredMode && (
            <Field orientation="responsive">
              <FieldLabel>{t("providers.resolvesAs")}</FieldLabel>
              <div>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => onChange({ ...draft, mode: offeredMode.value })}
                >
                  {t("providers.readAs", { mode: offeredMode.label })}
                </Button>
              </div>
            </Field>
          )}
          <ChoiceField
            id="provider-price-reference"
            label={t("prices.reference")}
            description={t("prices.referenceHistory")}
            value={referenceValue(draft.priceReference)}
            items={referenceItems(catalogs, referenceValue(draft.priceReference))}
            onChange={(v) => {
              const { priceReference: _, ...rest } = draft;
              const ref = referenceOf(v);
              onChange(ref ? { ...rest, priceReference: ref } : rest);
            }}
          />
        </>
      ) : (
        <CatalogFields draft={draft} catalog={catalog} choices={choices} onChange={onChange} />
      )}
      {choices.map((c) =>
        c.kind === "catalog" ? (
          <Field key="catalog" orientation="responsive">
            <FieldLabel>{t("providers.official")}</FieldLabel>
            <div>
              <Button
                type="button"
                variant="outline"
                onClick={() => onChange(fromCatalogTarget(c.target))}
              >
                {t("providers.useCatalog", { name: catalogName(c.target.provider) })}
              </Button>
            </div>
          </Field>
        ) : c.kind === "message" ? (
          <PrivateError key={c.text}>{c.text}</PrivateError>
        ) : null,
      )}
      {offered.length > 0 && (
        <Field orientation="responsive">
          <FieldLabel>{t("providers.dialects")}</FieldLabel>
          <ItemGroup>
            {offered.map((d) => {
              const r = resolved(d);
              const users = agentNames(agentsOf(d, agents));
              return (
                <Item key={d} size="compact" role="listitem">
                  <ItemContent className="min-w-0">
                    <ItemTitle className="font-normal">{users || t("providers.unused")}</ItemTitle>
                    {r && (
                      <ItemDescription className="truncate font-mono">{r.baseUrl}</ItemDescription>
                    )}
                  </ItemContent>
                  <ItemMeta className="font-mono max-sm:hidden">{d}</ItemMeta>
                  <Switch
                    checked={dialects.includes(d)}
                    aria-label={d}
                    onCheckedChange={(on) => toggle(d, on)}
                  />
                </Item>
              );
            })}
          </ItemGroup>
        </Field>
      )}
    </>
  );
}

function CatalogFields({
  draft,
  catalog,
  choices,
  onChange,
}: {
  draft: Extract<TargetDraft, { kind: "catalog" }>;
  catalog: CatalogProvider | undefined;
  choices: Choice[];
  onChange: (draft: TargetDraft) => void;
}) {
  const sites = catalog?.sites ?? [];
  const site = sites.find((s) => s.key === draft.site);
  const regions = [
    ...new Set([
      ...(site ? site.regions : sites.flatMap((s) => s.regions)),
      ...choices.flatMap((c) => (c.kind === "region" ? c.candidates : [])),
    ]),
  ];
  const endpointLabel = (key: string) => {
    const e = (site ? [site] : sites).flatMap((s) => s.endpoints).find((x) => x.key === key);
    return e?.purpose ? `${key} · ${e.purpose}` : key;
  };
  // An endpoint is chosen where the Node asks which, and kept shown once
  // chosen; a variable likewise.
  const endpointChoices = new Map<string, string[]>();
  for (const [d, key] of Object.entries(draft.endpoints)) endpointChoices.set(d, [key]);
  for (const c of choices)
    if (c.kind === "endpoint")
      endpointChoices.set(c.dialect, [
        ...new Set([...(endpointChoices.get(c.dialect) ?? []), ...c.candidates]),
      ]);
  const variables = [
    ...new Set([
      ...Object.keys(draft.variables),
      ...choices.flatMap((c) => (c.kind === "variable" ? [c.name] : [])),
    ]),
  ];
  const asked = (kind: Choice["kind"]) => choices.some((c) => c.kind === kind);
  return (
    <>
      {sites.length > 1 && (
        <ChoiceField
          id="provider-site"
          label={t("providers.site")}
          value={draft.site || unset}
          items={[
            { value: unset, label: t("providers.auto") },
            ...sites.map((s) => ({ value: s.key, label: s.key })),
          ]}
          invalid={asked("site")}
          onChange={(v) => onChange(siteChanged(draft, v === unset ? "" : v))}
        />
      )}
      {regions.length > 0 && (
        <ChoiceField
          id="provider-region"
          label={t("providers.region")}
          value={draft.region || unset}
          items={[
            { value: unset, label: t("providers.auto") },
            ...regions.map((r) => ({ value: r, label: r })),
          ]}
          invalid={asked("region")}
          onChange={(v) => onChange({ ...draft, region: v === unset ? "" : v, endpoints: {} })}
        />
      )}
      {[...endpointChoices].map(([d, keys]) => (
        <ChoiceField
          key={d}
          id={`provider-endpoint-${d}`}
          label={t("providers.endpoint", { dialect: d })}
          value={draft.endpoints[d] || unset}
          items={[
            { value: unset, label: t("providers.choose") },
            ...keys.map((k) => ({ value: k, label: endpointLabel(k) })),
          ]}
          invalid={!draft.endpoints[d]}
          onChange={(v) => {
            const { [d]: _, ...rest } = draft.endpoints;
            onChange({ ...draft, endpoints: v === unset ? rest : { ...rest, [d]: v } });
          }}
        />
      ))}
      {variables.map((name) => (
        <Field key={name} orientation="responsive">
          <FieldLabel htmlFor={`provider-var-${name}`}>{name}</FieldLabel>
          <Input
            id={`provider-var-${name}`}
            value={draft.variables[name] ?? ""}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) =>
              onChange({ ...draft, variables: { ...draft.variables, [name]: e.target.value } })
            }
          />
        </Field>
      ))}
    </>
  );
}

// siteChanged is draft at another site, used through what that site
// serves.
function siteChanged(draft: Extract<TargetDraft, { kind: "catalog" }>, site: string): TargetDraft {
  const { dialects: _, ...rest } = draft;
  return { ...rest, site, region: "", endpoints: {} };
}

function ChoiceField({
  id,
  label,
  value,
  items,
  description,
  invalid = false,
  onChange,
}: {
  id: string;
  label: string;
  description?: string;
  value: string;
  items: { value: string; label: string }[];
  invalid?: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <Field orientation="responsive" data-invalid={invalid || undefined}>
      <FieldContent>
        <FieldLabel htmlFor={id}>{label}</FieldLabel>
        {description && <FieldDescription>{description}</FieldDescription>}
      </FieldContent>
      <Select
        items={items}
        value={value}
        onValueChange={(v) => {
          if (typeof v === "string") onChange(v);
        }}
      >
        <SelectTrigger id={id} className="w-full" aria-invalid={invalid || undefined}>
          <SelectValue>{items.find((i) => i.value === value)?.label}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          {items.map((i) => (
            <SelectItem key={i.value} value={i.value}>
              {i.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </Field>
  );
}
