import { Fragment, useState, useSyncExternalStore } from "react";
import { identifierParts, maskFolder, masking, placeholder } from "./masking.ts";
import { t } from "./messages.ts";

export function useMasking() {
  return useSyncExternalStore(masking.subscribe, masking.get, masking.get).enabled;
}

export function useReveal(identity: unknown) {
  const mode = useSyncExternalStore(masking.subscribe, masking.get, masking.get);
  const [shown, setShown] = useState<{ mode: typeof mode; identity: unknown }>();
  const revealed = shown?.mode === mode && shown.identity === identity;
  return {
    enabled: mode.enabled,
    hidden: mode.enabled && !revealed,
    toggle: () => setShown(revealed ? undefined : { mode, identity }),
  };
}

// A reveal belongs to this occurrence, even when the same value appears
// elsewhere. Keep the surrounding link or menu from acting on the click.
export function Masked({
  value,
  replacement = placeholder,
}: {
  value: string;
  replacement?: string;
}) {
  const { enabled, hidden, toggle } = useReveal(value);
  if (!enabled || !value || value === replacement) return value;
  return (
    // biome-ignore lint/a11y/useSemanticElements: The identifier can be inside a navigation button or link.
    <span
      role="button"
      tabIndex={0}
      className="pointer-events-auto relative cursor-pointer rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
      aria-label={hidden ? t("mask.reveal") : value}
      title={hidden ? undefined : value}
      onPointerDown={(event) => event.stopPropagation()}
      onClick={(event) => {
        event.preventDefault();
        event.stopPropagation();
        toggle();
      }}
      onKeyDown={(event) => {
        if (event.key === "Enter" || event.key === " ") {
          event.preventDefault();
          event.stopPropagation();
          toggle();
        }
      }}
    >
      {hidden ? replacement : value}
    </span>
  );
}

export function MaskedFolder({ name, path }: { name: string; path: string }) {
  return <Masked value={name} replacement={maskFolder(name, path)} />;
}

export function MaskedText({ value }: { value: string }) {
  if (!useMasking()) return value;
  return (
    <Fragment key={value}>
      {identifierParts(value).map((part) =>
        part.hidden ? <Masked key={part.offset} value={part.text} /> : part.text,
      )}
    </Fragment>
  );
}

export function MaskedTitle({
  title,
  maskedTitle,
}: {
  title: string;
  maskedTitle?: string | undefined;
}) {
  return maskedTitle === undefined ? (
    <MaskedText value={title} />
  ) : (
    <Masked value={title} replacement={maskedTitle} />
  );
}
