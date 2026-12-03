import type { Remote } from "@bowl42/keywire/state";
import { Route01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  decodeRouter,
  decodeRouterSettings,
  ROUTER_SETTINGS,
  ROUTERS,
  type RouterInfo,
  type Session,
  saveRouter,
  setRouter,
} from "@vandra/app";
import { useState } from "react";
import { ComposerModePicker } from "@/components/composer-select";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { noRows, useCollection } from "../node/hooks.ts";

const follow = "\u0000";
function routerLabel(info: RouterInfo) {
  return info.capabilities.includes("content") ? `${info.name} · Reads turn content` : info.name;
}
function useRouters(client: Remote) {
  const rows = useCollection(client, ROUTERS);
  const settings = useCollection(client, ROUTER_SETTINGS);
  const routers = (rows ?? noRows).map((r) => decodeRouter(r.data));
  const held = settings?.[0] && decodeRouterSettings(settings[0].data);
  return {
    routers,
    value: held?.router || "manual",
    ready: rows !== undefined && settings !== undefined,
  };
}
function itemsOf(routers: RouterInfo[], value: string) {
  const items = [
    { value: "manual", label: "Manual" },
    ...routers.map((r) => ({ value: r.id, label: routerLabel(r) })),
  ];
  if (!items.some((i) => i.value === value))
    items.push({ value, label: `${value} · Unavailable here (uses Manual)` });
  return items;
}
export function RouterSettings({ client }: { client: Remote }) {
  const { routers, value, ready } = useRouters(client);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const items = itemsOf(routers, value);
  return (
    <FieldGroup>
      <Field orientation="responsive">
        <FieldLabel htmlFor="network-router">Bridge router</FieldLabel>
        <Select
          items={items}
          value={value}
          disabled={!ready || saving}
          onValueChange={(v) => {
            if (typeof v !== "string") return;
            setError("");
            setSaving(true);
            void saveRouter(client, v)
              .then((out) => {
                if (!out.accepted) setError(out.message);
              })
              .catch(() => setError("Could not save router. Try again."))
              .finally(() => setSaving(false));
          }}
        >
          <SelectTrigger id="network-router" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {items.map((i) => (
              <SelectItem key={i.value} value={i.value}>
                {i.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <FieldDescription>
          Network default for bridged turns. Manual follows the model picker. Sticky keeps the
          previous upstream and switches only when it is unreachable.
        </FieldDescription>
        {error && <FieldError>{error}</FieldError>}
      </Field>
    </FieldGroup>
  );
}
export function SessionRouter({ client, session }: { client: Remote; session: Session }) {
  const { routers, value, ready } = useRouters(client);
  const [error, setError] = useState("");
  const effective = session.router || value;
  const items = [
    {
      value: follow,
      label: `Network default · ${itemsOf(routers, effective).find((i) => i.value === effective)?.label}`,
    },
    ...itemsOf(routers, session.router || "manual"),
  ];
  return (
    <>
      <ComposerModePicker
        title="Bridge router"
        label={(name) => `Bridge router: ${name}`}
        value={session.router || follow}
        modes={items.map((i) => ({
          ...i,
          description:
            i.value === "manual"
              ? "Follow the model picker"
              : i.value === "sticky"
                ? "Keep the previous upstream while reachable"
                : "Applies from the next turn",
          icon: <HugeiconsIcon icon={Route01Icon} strokeWidth={2} />,
        }))}
        onValueChange={(v) => {
          if (!ready) return;
          setError("");
          void setRouter(client, session.id, v === follow ? "" : v)
            .then((out) => {
              if (!out.accepted) setError(out.message);
            })
            .catch(() => setError("Could not save router. Try again."));
        }}
      />
      {error && <FieldError>{error}</FieldError>}
    </>
  );
}
