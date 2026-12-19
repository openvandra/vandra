import { Cancel01Icon, PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { decodeVoiceReach, VOICE_ROUTES, type Voice } from "@vandra/app";
import { useMemo } from "react";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Field, FieldContent, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { useCollections } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { Masked } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { noneReaches, reachOf } from "./voiceReach.ts";

// VoiceAddresses edits an engine's addresses, one field each, with always
// one to type in.
export function VoiceAddresses({
  id,
  urls,
  placeholder,
  onChange,
  error,
}: {
  id: string;
  urls: string[];
  placeholder: string;
  onChange: (urls: string[]) => void;
  error?: string | false;
}) {
  const rows = urls.length > 0 ? urls : [""];
  return (
    <Field orientation="responsive" {...(error ? { "data-invalid": true } : {})}>
      <FieldLabel htmlFor={`${id}-0`}>{t("voice.addresses")}</FieldLabel>
      <FieldContent className="w-full min-w-0 gap-2">
        {rows.map((url, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: an address is edited in place; its position is its identity.
          <div key={i} className="flex min-w-0 items-center gap-2">
            <Input
              id={`${id}-${i}`}
              className="min-w-0 flex-1"
              value={url}
              placeholder={placeholder}
              autoComplete="off"
              spellCheck={false}
              aria-invalid={error ? true : undefined}
              onChange={(e) => onChange(rows.map((u, j) => (j === i ? e.target.value : u)))}
            />
            {rows.length > 1 && (
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={t("voice.removeAddress")}
                onClick={() => onChange(rows.filter((_, j) => j !== i))}
              >
                <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
              </Button>
            )}
          </div>
        ))}
        <div>
          <Button type="button" variant="ghost" size="sm" onClick={() => onChange([...rows, ""])}>
            <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} data-icon="inline-start" />
            {t("voice.addAddress")}
          </Button>
        </div>
        {error && <FieldError>{error}</FieldError>}
      </FieldContent>
    </Field>
  );
}

// VoiceMachines is whether each Node reaches the engine held, and by
// which address.
export function VoiceMachines({ nodes, held }: { nodes: NodeClient[]; held: Voice }) {
  // biome-ignore lint/correctness/useExhaustiveDependencies: The clients themselves, not the array holding them.
  const clients = useMemo(() => nodes.map((n) => n.client), [...nodes.map((n) => n.client)]);
  const rows = useCollections(clients, VOICE_ROUTES);
  const reaches = nodes.map((_, i) => {
    const row = rows[i]?.find((r) => r.id === VOICE_ROUTES);
    return row && decodeVoiceReach(row.data);
  });
  return (
    <Field
      orientation="responsive"
      {...(noneReaches(reaches, held) ? { "data-invalid": true } : {})}
    >
      <FieldLabel>{t("voice.machines")}</FieldLabel>
      <FieldContent className="w-full min-w-0 gap-2">
        <ul className="flex flex-col gap-2">
          {nodes.map((n, i) => {
            const { url, latencyMs } = reachOf(reaches[i], held);
            const address = url === undefined ? undefined : url || t("voice.default");
            const latency = t("voice.latency", { ms: latencyMs ?? 0 });
            const at = address === undefined ? undefined : `${address} · ${latency}`;
            // On a phone a long address is cut, not its latency or the
            // machine's name.
            return (
              <li key={n.entry.key} className="flex min-w-0 items-center gap-2 text-sm">
                <StatusMark tone={at ? "success" : "neutral"} label={at ?? t("voice.unreached")} />
                <span className="max-w-1/2 shrink-0 truncate">
                  <Masked value={n.entry.name} />
                </span>
                {at && (
                  <span className="ms-auto flex min-w-0 gap-1 text-muted-foreground" title={at}>
                    <span className="min-w-0 truncate">{address}</span>
                    <span className="shrink-0">· {latency}</span>
                  </span>
                )}
              </li>
            );
          })}
        </ul>
        {noneReaches(reaches, held) && <FieldError>{t("voice.noneReaches")}</FieldError>}
      </FieldContent>
    </Field>
  );
}
