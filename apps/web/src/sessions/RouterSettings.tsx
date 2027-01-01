import { Route01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  decodeRouter,
  decodeRouterSettings,
  effectiveRouter,
  isNetworkRouter,
  previewRouter,
  ROUTER_SETTINGS,
  ROUTERS,
  type RouterInfo,
  removeRouterBinding,
  routerChoice,
  type Session,
  saveRouter,
  setRouter,
  uriNodeId,
} from "@vandra/app";
import { Fragment, useEffect, useRef, useState } from "react";
import { ComposerAttachItem, ComposerPinned } from "@/components/composer";
import { ComposerModePicker } from "@/components/composer-select";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { InputGroupSheetContext } from "@/components/ui/input-group";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { noRows, useCollection } from "../node/hooks.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { LatestGuard } from "./paramQueue.ts";

const follow = "\u0000";
function routerLabel(info: RouterInfo) {
  return info.capabilities.includes("content") ? `${info.name} · Reads turn content` : info.name;
}
function useRouters(client: Remote, node: string | undefined) {
  const rows = useCollection(client, ROUTERS);
  const settings = useCollection(client, ROUTER_SETTINGS);
  const routers = (rows ?? noRows).map((r) => decodeRouter(r.data));
  const held = settings?.[0] && decodeRouterSettings(settings[0].data);
  return {
    routers,
    held,
    value: effectiveRouter(held, node ? uriNodeId(node) : ""),
    ready: rows !== undefined && settings !== undefined,
  };
}
function itemsOf(routers: RouterInfo[], value: string) {
  const items = [
    { value: "manual", label: "Manual", description: "follows the model picker" },
    ...routers.map((r) => ({
      value: r.id,
      label: routerLabel(r),
      description: isNetworkRouter(r) ? "Network plugin" : "configured command",
    })),
  ];
  if (!items.some((i) => i.value === value))
    items.push({ value, label: `${value} · Unavailable here`, description: "uses Manual" });
  return items;
}
export function RouterSettings({
  client,
  node,
  peers,
}: {
  client: Remote;
  node: string | undefined;
  peers: string[];
}) {
  const { routers, value, ready, held } = useRouters(client, node);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const here = node ? uriNodeId(node) : "";
  const members = peers.map(uriNodeId);
  const shared = routers.filter(isNetworkRouter);
  const hasTable = !!Object.keys(held?.nodes ?? {}).length;
  const [draft, setDraft] = useState<{ choice: string | Record<string, string>; source: string }>();
  const source = JSON.stringify([held?.changedMs.toString(), held?.router, held?.nodes]);
  const pending = draft?.source === source ? draft?.choice : undefined;
  function setPending(choice: string | Record<string, string> | undefined) {
    setDraft(choice === undefined ? undefined : { choice, source });
  }
  const preview = pending === undefined ? undefined : previewRouter(held, members, pending);
  function submit(choice: string | Record<string, string>) {
    setSaving(true);
    setError("");
    void saveRouter(client, choice, true)
      .then((out) => {
        if (!out.accepted) setError(out.message);
        else setPending(undefined);
      })
      .catch(() => setError("Could not save router. Try again."))
      .finally(() => setSaving(false));
  }
  const items = itemsOf(routers, value);
  return (
    <FieldGroup>
      <Field orientation="responsive">
        <FieldLabel htmlFor="network-router">Bridge router</FieldLabel>
        <Select
          items={items}
          value={value}
          disabled={!ready || saving || !here}
          onValueChange={(v) => {
            if (typeof v !== "string" || v === "Unbound") return;
            setError("");
            setPending(
              routerChoice(
                held,
                here,
                members,
                v,
                shared.map((r) => r.id),
              ),
            );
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
        {hasTable && !preview && held && (
          <>
            <FieldDescription>
              Selecting a router changes this Node only. Manual clears the Network table.
            </FieldDescription>
            <Button
              variant="outline"
              disabled={!ready || saving}
              onClick={() => setPending(held.nodes)}
            >
              Review bindings
            </Button>
            {shared.map((router) => (
              <Button
                key={router.id}
                variant="outline"
                disabled={!ready || saving}
                onClick={() => setPending(router.id)}
              >
                Preview {router.name} for all Nodes
              </Button>
            ))}
          </>
        )}
        {preview && (
          <>
            <FieldDescription>
              {preview.network
                ? `Replace all Network bindings with ${preview.choice}?`
                : "Review the complete table. Remove missing Nodes only if they have left the Network."}
            </FieldDescription>
            {preview.changes.map(({ node: id, from, to, removable }) => (
              <Fragment key={id}>
                <FieldDescription>
                  {id === here ? "This Node " : ""}
                  {id} · {from} → {to}
                  {id === here &&
                    routers
                      .find((r) => r.id === to.split("@")[0])
                      ?.capabilities.includes("content") &&
                    " · Reads turn content"}
                </FieldDescription>
                {removable && (
                  <Button
                    variant="outline"
                    disabled={saving}
                    onClick={() => {
                      if (typeof preview.choice !== "string")
                        setPending(removeRouterBinding(preview.choice, id));
                    }}
                  >
                    Remove binding
                  </Button>
                )}
              </Fragment>
            ))}
            <Button
              disabled={
                !ready ||
                saving ||
                (typeof preview.choice !== "string" && !Object.keys(preview.choice).length)
              }
              onClick={() => submit(preview.choice)}
            >
              {preview.network ? "Confirm Network replacement" : "Confirm all bindings"}
            </Button>
            <Button variant="outline" disabled={saving} onClick={() => setPending(undefined)}>
              Cancel
            </Button>
          </>
        )}
        {error && <PrivateError>{error}</PrivateError>}
      </Field>
    </FieldGroup>
  );
}
// The + menu always offers the choice; only a differing override gets a chip.
export function useSessionRouter(
  client: Remote,
  node: string | undefined,
  session: Session,
  canBridge: boolean,
) {
  const { routers, value, ready } = useRouters(client, node);
  const [error, setError] = useState("");
  const [open, setOpen] = useState(false);
  const guard = useRef(new LatestGuard());
  useEffect(() => {
    if (!session.id) return;
    const g = guard.current;
    g.reset();
    setError("");
    return () => {
      g.reset();
    };
  }, [session.id]);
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
              const seq = guard.current.next();
              setError("");
              void setRouter(client, session.id, v === follow ? "" : v)
                .then((out) => {
                  if (!guard.current.isCurrent(seq)) return;
                  if (!out.accepted) setError(out.message);
                })
                .catch(() => {
                  if (!guard.current.isCurrent(seq)) return;
                  setError("Could not save router. Try again.");
                });
            }}
          />
          {error && <PrivateError>{error}</PrivateError>}
        </InputGroupSheetContext>
      </ComposerPinned>
    ) : undefined,
  };
}
