import {
  AgentAppProjectSection,
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  Input,
  Select,
  Switch,
} from "agentui/native";
import { View } from "nsh";
import {
  type ConfigForm,
  type ConfigObject,
  type ConfigSchema,
  type ConfigValue,
  configDefaults,
  removeConfigRow,
} from "../../../web/src/sessions/admissionForm.ts";
import { sharedText } from "./messages.ts";

export function AdmissionFields(props: {
  schema: ConfigSchema;
  value?: ConfigValue;
  path: string;
  form: ConfigForm;
  presence: Record<string, boolean>;
  disabled: boolean;
  onChange: (value: ConfigValue) => void;
  onForm: (form: ConfigForm) => void;
  onPresence: (presence: Record<string, boolean>) => void;
}) {
  const schema = props.schema;
  if (schema.type === "object") {
    return (
      <FieldGroup>
        <Each of={Object.entries(schema.properties ?? {})}>
          {(entry) => {
            const [key, field] = entry();
            return (
              <AdmissionFields
                {...props}
                schema={field}
                path={`${props.path}/${key}`}
                value={(props.value as ConfigObject | undefined)?.[key]}
                onChange={(value) =>
                  props.onChange({ ...(props.value as ConfigObject), [key]: value })
                }
              />
            );
          }}
        </Each>
      </FieldGroup>
    );
  }
  if (schema.type === "array") {
    const rows = () => (Array.isArray(props.value) ? props.value : []);
    return (
      <AgentAppProjectSection title={schema.title ?? ""}>
        <FieldGroup>
          <Each of={rows()}>
            {(row, index) => (
              <Card>
                <CardHeader>
                  <CardTitle>
                    {sharedText("joining.entry").replace("{number}", String(index() + 1))}
                  </CardTitle>
                </CardHeader>
                <CardContent>
                  <AdmissionFields
                    {...props}
                    schema={schema.items!}
                    value={row()}
                    path={`${props.path}/${index()}`}
                    onChange={(value) =>
                      props.onChange(rows().map((old, i) => (i === index() ? value : old)))
                    }
                  />
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={props.disabled}
                    onPress={() => {
                      props.onForm({
                        ...props.form,
                        secrets: removeConfigRow(props.form.secrets, props.path, index()),
                      });
                      props.onPresence(removeConfigRow(props.presence, props.path, index()));
                      props.onChange(rows().filter((_, i) => i !== index()));
                    }}
                  >
                    {sharedText("joining.remove")}
                  </Button>
                </CardContent>
              </Card>
            )}
          </Each>
          <Button
            variant="outline"
            disabled={props.disabled || rows().length >= (schema.maxItems ?? 0)}
            onPress={() => props.onChange([...rows(), configDefaults(schema.items!)])}
          >
            {sharedText("joining.add")}
          </Button>
        </FieldGroup>
      </AgentAppProjectSection>
    );
  }
  const label = schema.title ?? props.path.split("/").at(-1) ?? "";
  return (
    <Field orientation="responsive">
      <FieldLabel text={label} />
      <View class="w-full min-w-0 gap-2 col-start-5 col-span-8">
        {schema.secret ? (
          <View class="flex-row gap-2">
            <Input
              type="password"
              testID={`admission:${props.path}`}
              accessibilityLabel={label}
              class="flex-1"
              disabled={props.disabled}
              value={props.form.secrets[props.path] ?? ""}
              placeholder={sharedText(
                props.presence[props.path] && !Object.hasOwn(props.form.secrets, props.path)
                  ? "joining.secretSet"
                  : "joining.secretNotSet",
              )}
              onValueChange={(event) =>
                props.onForm({
                  ...props.form,
                  secrets: {
                    ...props.form.secrets,
                    [props.path]: event.value.slice(0, schema.maxLength),
                  },
                })
              }
            />
            <Button
              variant="outline"
              disabled={props.disabled}
              onPress={() =>
                props.onForm({
                  ...props.form,
                  secrets: { ...props.form.secrets, [props.path]: "" },
                })
              }
            >
              {sharedText("joining.clear")}
            </Button>
          </View>
        ) : schema.type === "boolean" ? (
          <Switch
            accessibilityLabel={label}
            checked={props.value === true}
            disabled={props.disabled}
            onCheckedChange={(event) => props.onChange(event.checked)}
          />
        ) : schema.enum ? (
          <Select
            accessibilityLabel={label}
            value={typeof props.value === "string" ? props.value : ""}
            disabled={props.disabled}
            items={schema.enum.map((value) => ({ value, title: value }))}
            onChange={(event) => {
              if (event.value !== null) props.onChange(event.value);
            }}
          />
        ) : (
          <Input
            testID={`admission:${props.path}`}
            accessibilityLabel={label}
            disabled={props.disabled}
            value={
              typeof props.value === "string" || typeof props.value === "number"
                ? String(props.value)
                : ""
            }
            onValueChange={(event) =>
              props.onChange(
                schema.type === "integer"
                  ? Number(event.value.slice(0, schema.maxLength))
                  : event.value.slice(0, schema.maxLength),
              )
            }
          />
        )}
        <If when={schema.description}>
          <FieldDescription>{schema.description ?? ""}</FieldDescription>
        </If>
      </View>
    </Field>
  );
}
