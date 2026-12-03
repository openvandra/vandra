import { useId } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { t } from "../shared/messages.ts";
import {
  type ConfigForm,
  type ConfigSchema,
  type ConfigValue,
  configDefaults,
  removeConfigRow,
} from "./admissionForm.ts";

export function AdmissionFields({
  schema,
  value,
  path = "",
  form,
  held,
  change,
  update,
  remove,
  invalidPath,
  errorId,
}: {
  invalidPath?: string | undefined;
  errorId?: string | undefined;
  schema: ConfigSchema;
  value: ConfigValue | undefined;
  path?: string;
  form: ConfigForm;
  held: Record<string, boolean>;
  change: (value: ConfigValue) => void;
  update: (form: ConfigForm) => void;
  remove: (path: string, index: number) => void;
}) {
  const id = useId();
  const props = { form, held, update, remove, invalidPath, errorId };
  const inputProps = {
    "data-config-path": path,
    "aria-invalid": invalidPath === path || undefined,
    "aria-describedby": invalidPath === path ? errorId : undefined,
  };
  if (schema.type === "object")
    return (
      <FieldGroup>
        {Object.entries(schema.properties ?? {}).map(([key, s]) => (
          <AdmissionFields
            key={key}
            schema={s}
            value={(value as Record<string, ConfigValue> | undefined)?.[key]}
            path={`${path}/${key}`}
            {...props}
            change={(v) => change({ ...(value as Record<string, ConfigValue>), [key]: v })}
          />
        ))}
      </FieldGroup>
    );
  if (schema.type === "array") {
    const rows = Array.isArray(value) ? value : [];
    return (
      <AgentAppProjectSection title={schema.title}>
        <FieldGroup>
          {rows.map((row, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: Controlled fields are identified by their protocol path.
            <Card size="sm" key={`${path}/${i}`}>
              <CardHeader>
                <CardTitle>
                  {typeof row === "object" &&
                  row !== null &&
                  !Array.isArray(row) &&
                  (row.name || row.id)
                    ? String(row.name || row.id)
                    : t("joining.entry", { number: i + 1 })}
                </CardTitle>
                <CardAction>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      update({ ...form, secrets: removeConfigRow(form.secrets, path, i) });
                      remove(path, i);
                      change(rows.filter((_, n) => n !== i));
                    }}
                  >
                    {t("joining.remove")}
                  </Button>
                </CardAction>
              </CardHeader>
              <CardContent>
                <AdmissionFields
                  schema={schema.items!}
                  value={row}
                  path={`${path}/${i}`}
                  {...props}
                  change={(v) => change(rows.map((old, n) => (n === i ? v : old)))}
                />
              </CardContent>
            </Card>
          ))}
          <Button
            type="button"
            variant="outline"
            disabled={rows.length >= schema.maxItems!}
            onClick={() => change([...rows, configDefaults(schema.items!)])}
          >
            {t("joining.add")}
          </Button>
        </FieldGroup>
      </AgentAppProjectSection>
    );
  }
  const label = schema.title ?? path.split("/").at(-1);
  return (
    <Field orientation="responsive" data-invalid={invalidPath === path || undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <FieldContent className="w-full min-w-0">
        {schema.secret ? (
          <div className="flex gap-2">
            <Input
              {...inputProps}
              id={id}
              type="password"
              autoComplete="new-password"
              value={form.secrets[path] ?? ""}
              placeholder={
                held[path] && !Object.hasOwn(form.secrets, path)
                  ? t("joining.secretSet")
                  : t("joining.secretNotSet")
              }
              onChange={(e) =>
                update({ ...form, secrets: { ...form.secrets, [path]: e.target.value } })
              }
            />
            <Button
              type="button"
              variant="outline"
              onClick={() => update({ ...form, secrets: { ...form.secrets, [path]: "" } })}
            >
              {t("joining.clear")}
            </Button>
          </div>
        ) : schema.type === "boolean" ? (
          <Switch {...inputProps} id={id} checked={value === true} onCheckedChange={change} />
        ) : schema.enum ? (
          <Select
            value={typeof value === "string" ? value : ""}
            onValueChange={(v) => {
              if (v !== null) change(v);
            }}
          >
            <SelectTrigger id={id} {...inputProps}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {schema.enum.map((v) => (
                <SelectItem key={v} value={v}>
                  {v}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : (
          <Input
            {...inputProps}
            id={id}
            type={schema.type === "integer" ? "number" : "text"}
            value={typeof value === "string" || typeof value === "number" ? value : ""}
            onChange={(e) =>
              change(schema.type === "integer" ? Number(e.target.value) : e.target.value)
            }
          />
        )}
        {schema.description && <FieldDescription>{schema.description}</FieldDescription>}
      </FieldContent>
    </Field>
  );
}
