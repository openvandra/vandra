import { type FormEvent, useState } from "react";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { focusOnOpen } from "../shared/focusOnOpen.ts";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { validateRelay } from "./relays.ts";

// RelayAddressForm adds a relay by its address. An address offered by an
// add-relay link starts in the field, waiting to be added by hand.
export function RelayAddressForm({
  urls,
  disabled,
  initial = "",
  save,
  onAdded,
}: {
  urls: string[];
  disabled: boolean;
  initial?: string;
  save: (urls: string[]) => Promise<boolean>;
  onAdded?: () => void;
}) {
  const [url, setUrl] = useState(initial);
  const [invalid, setInvalid] = useState<ReturnType<typeof validateRelay>>();
  const add = async (event: FormEvent) => {
    event.preventDefault();
    if (disabled) return;
    const value = url.trim();
    const validation = validateRelay(value, urls);
    setInvalid(validation);
    if (!validation && (await save([...urls, value]))) {
      setUrl("");
      onAdded?.();
    }
  };
  return (
    <form onSubmit={(event) => void add(event)} noValidate>
      <Field data-invalid={Boolean(invalid) || undefined}>
        <div className="flex items-center gap-2">
          <Input
            aria-label={t("relay.url")}
            placeholder="wss://relay.example.com/"
            className="font-mono"
            value={url}
            disabled={disabled}
            autoComplete="off"
            spellCheck={false}
            autoFocus={Boolean(initial) && focusOnOpen()}
            aria-invalid={Boolean(invalid) || undefined}
            aria-describedby={invalid ? "relay-url-error" : undefined}
            onChange={(event) => {
              setUrl(event.target.value);
              setInvalid(undefined);
            }}
          />
          <Button type="submit" variant="outline" disabled={disabled}>
            {t("relay.add")}
          </Button>
        </div>
        {invalid && <FieldError id="relay-url-error">{t(invalid)}</FieldError>}
      </Field>
    </form>
  );
}
