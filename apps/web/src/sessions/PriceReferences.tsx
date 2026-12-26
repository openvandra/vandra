import { Cancel01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { API, command, type PriceReference, type Prices } from "@vandra/app";
import { type FormEvent, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { noReference, referenceItems, referenceOf, referenceValue } from "./priceReference.ts";
import { useProviderCatalog } from "./useProviderCatalog.ts";

// PriceReferences are the public prices the Node prices the requests
// through a provider of an agent's own configuration at, by its name;
// one is added or removed here.
export function PriceReferences({
  client,
  prices,
}: {
  client: Remote;
  prices: Prices | undefined;
}) {
  const catalogs = useProviderCatalog(client, [])?.providers ?? [];
  const references = Object.entries(prices?.references ?? {}).sort(([a], [b]) =>
    a.localeCompare(b),
  );
  const [provider, setProvider] = useState("");
  const [value, setValue] = useState(noReference);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const items = referenceItems(catalogs);
  const label = (ref: PriceReference) => {
    const v = referenceValue(ref);
    return referenceItems(catalogs, v).find((i) => i.value === v)?.label ?? "";
  };
  async function set(name: string, reference: PriceReference | undefined) {
    setBusy(true);
    setError("");
    try {
      await command(client, API.nodeSetPriceReference, {
        provider: name,
        ...(reference ? { reference } : {}),
      });
      return true;
    } catch (e) {
      setError(t("command.rejected", { message: e instanceof Error ? e.message : String(e) }));
      return false;
    } finally {
      setBusy(false);
    }
  }
  async function add(e: FormEvent) {
    e.preventDefault();
    const ref = referenceOf(value);
    if (!ref || !provider.trim()) return;
    if (await set(provider.trim(), ref)) {
      setProvider("");
      setValue(noReference);
    }
  }
  return (
    <Popover>
      <PopoverTrigger render={<Button variant="outline" size="sm" />}>
        <span className="text-muted-foreground">{t("prices.reference")}</span>
        {references.length}
      </PopoverTrigger>
      <PopoverContent align="end" sheetTitle={t("prices.reference")} className="w-96">
        <p className="text-muted-foreground text-sm">{t("prices.referenceHistory")}</p>
        {references.length > 0 && (
          <ItemGroup>
            {references.map(([name, ref]) => (
              <Item key={name} size="compact" role="listitem">
                <ItemContent className="min-w-0">
                  <ItemTitle className="truncate font-mono">
                    <Masked value={name} />
                  </ItemTitle>
                  <ItemDescription className="truncate">{label(ref)}</ItemDescription>
                </ItemContent>
                <ItemActions>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    disabled={busy}
                    aria-label={t("prices.removeReference", { provider: name })}
                    onClick={() => void set(name, undefined)}
                  >
                    <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
                  </Button>
                </ItemActions>
              </Item>
            ))}
          </ItemGroup>
        )}
        <form className="flex gap-2" onSubmit={(e) => void add(e)}>
          <Input
            className="min-w-0"
            value={provider}
            placeholder={t("prices.referenceProvider")}
            aria-label={t("prices.referenceProvider")}
            maxLength={64}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setProvider(e.target.value)}
          />
          <Select
            items={items}
            value={value}
            onValueChange={(v) => {
              if (typeof v === "string") setValue(v);
            }}
          >
            <SelectTrigger aria-label={t("prices.reference")}>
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
          <Button
            type="submit"
            disabled={busy || !provider.trim() || referenceOf(value) === undefined}
          >
            {t("prices.addReference")}
          </Button>
        </form>
        {error && <PrivateError>{error}</PrivateError>}
      </PopoverContent>
    </Popover>
  );
}
