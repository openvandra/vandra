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
import { ComposerAttachItem, ComposerPinned } from "@/components/composer";
import { ComposerModePicker } from "@/components/composer-select";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { InputGroupSheetContext } from "@/components/ui/input-group";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { noRows, useCollection } from "../node/hooks.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";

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
    { value: "manual", label: "Manual", description: "follows the model picker" },
    ...routers.map((r) => ({
      value: r.id,
      label: routerLabel(r),
      description: r.id === "sticky" ? "keeps the last upstream" : "configured command",
    })),
  ];
  if (!items.some((i) => i.value === value))
    items.push({ value, label: `${value} · Unavailable here`, description: "uses Manual" });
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
            <SelectValue>{items.find((i) => i.value === value)?.label}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {items.map((i) => (
              <SelectItem key={i.value} value={i.value}>
                {i.label} — {i.description}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {error && <FieldError>{error}</FieldError>}
      </Field>
    </FieldGroup>
  );
}
// The + menu always offers the choice; only a differing override gets a chip.
export function useSessionRouter(client: Remote, session: Session, canBridge: boolean) {
  const { routers, value, ready } = useRouters(client);
  const [error, setError] = useState("");
  const [open, setOpen] = useState(false);
  const overridden = ready && session.router !== "" && session.router !== value;
  const items = [
    {
      value: follow,
      label: `Network default · ${itemsOf(routers, value).find((i) => i.value === value)?.label}`,
      description: "Follows the Network setting",
    },
    ...itemsOf(routers, session.router || "manual"),
  ];
  const icon = <HugeiconsIcon icon={Route01Icon} strokeWidth={2} />;
  return {
    menu: canBridge ? (
      <ComposerAttachItem icon={icon} disabled={!ready} onClick={() => setOpen(true)}>
        Bridge router
      </ComposerAttachItem>
    ) : undefined,
    picker: canBridge ? (
      <ComposerPinned>
        <InputGroupSheetContext value={null}>
          <ComposerModePicker
            title="Bridge router"
            label={(name) => `Bridge router: ${name}`}
            value={session.router || follow}
            modes={items.map((i) => ({ ...i, icon }))}
            {...(!overridden ? { className: "hidden" } : {})}
            open={open}
            onOpenChange={setOpen}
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
        </InputGroupSheetContext>
      </ComposerPinned>
    ) : undefined,
  };
}
