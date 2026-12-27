import type { CatalogProvider, ProviderResolution } from "@vandra/app";
import { Field, FieldLabel, Input } from "agentui/native";
import {
  type Choice,
  choicesOf,
  type TargetDraft,
} from "../../../web/src/sessions/providerTarget.ts";
import { FieldFill } from "./FieldRow.tsx";
import { sharedText } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

type CatalogDraft = Extract<TargetDraft, { kind: "catalog" }>;
export function ProviderCatalogFields(props: {
  draft: CatalogDraft;
  catalog?: CatalogProvider;
  resolution?: ProviderResolution;
  onChange: (draft: CatalogDraft) => void;
}) {
  const sites = () => props.catalog?.sites ?? [];
  const choices = () => choicesOf(props.resolution?.problems ?? []);
  const asked = (kind: Choice["kind"]) => choices().some((choice) => choice.kind === kind);
  const regions = () => [
    ...new Set([
      ...(sites().find((s) => s.key === props.draft.site)?.regions ??
        sites().flatMap((s) => s.regions)),
      ...choices().flatMap((c) => (c.kind === "region" ? c.candidates : [])),
    ]),
  ];
  const endpoints = () => {
    const result = new Map<string, string[]>();
    for (const [dialect, key] of Object.entries(props.draft.endpoints)) result.set(dialect, [key]);
    for (const choice of choices())
      if (choice.kind === "endpoint")
        result.set(choice.dialect, [
          ...new Set([...(result.get(choice.dialect) ?? []), ...choice.candidates]),
        ]);
    return [...result];
  };
  const variables = () => [
    ...new Set([
      ...Object.keys(props.draft.variables),
      ...choices().flatMap((c) => (c.kind === "variable" ? [c.name] : [])),
    ]),
  ];
  return (
    <>
      <If when={sites().length > 1}>
        <ChoiceField
          label={sharedText("providers.site")}
          value={props.draft.site}
          unset={sharedText("providers.auto")}
          options={sites().map((site) => site.key)}
          invalid={asked("site")}
          onChange={(site) => {
            const { dialects: _, ...rest } = props.draft;
            props.onChange({ ...rest, site, region: "", endpoints: {} });
          }}
        />
      </If>
      <If when={regions().length > 0}>
        <ChoiceField
          label={sharedText("providers.region")}
          value={props.draft.region}
          unset={sharedText("providers.auto")}
          options={regions()}
          invalid={asked("region")}
          onChange={(region) => props.onChange({ ...props.draft, region, endpoints: {} })}
        />
      </If>
      <Each of={endpoints()}>
        {(entry) => (
          <ChoiceField
            label={sharedText("providers.endpoint").replace("{dialect}", entry()[0])}
            value={props.draft.endpoints[entry()[0]] ?? ""}
            unset={sharedText("providers.choose")}
            options={entry()[1]}
            invalid={!props.draft.endpoints[entry()[0]]}
            onChange={(endpoint) => {
              const next = { ...props.draft.endpoints };
              if (endpoint) next[entry()[0]] = endpoint;
              else delete next[entry()[0]];
              props.onChange({ ...props.draft, endpoints: next });
            }}
          />
        )}
      </Each>
      <Each of={variables()}>
        {(name) => (
          <Field orientation="responsive">
            <FieldLabel text={name()} />
            <Input
              value={props.draft.variables[name()] ?? ""}
              onValueChange={(event) =>
                props.onChange({
                  ...props.draft,
                  variables: { ...props.draft.variables, [name()]: event.value },
                })
              }
            />
          </Field>
        )}
      </Each>
    </>
  );
}

/** One of options, or none yet; marked where the Node needs it chosen. */
function ChoiceField(props: {
  label: string;
  value: string;
  unset: string;
  options: string[];
  invalid: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <Field orientation="responsive" invalid={props.invalid}>
      <FieldLabel text={props.label} />
      <FieldFill>
        <WorkspaceChoice
          field
          class="w-full"
          title={props.label}
          value={props.value ? `chosen:${props.value}` : "unset"}
          items={[
            { value: "unset", label: props.unset },
            ...props.options.map((value) => ({ value: `chosen:${value}`, label: value })),
          ]}
          onValueChange={(value) => props.onChange(value === "unset" ? "" : value.slice(7))}
        />
      </FieldFill>
    </Field>
  );
}
