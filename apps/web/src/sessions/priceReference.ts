import { create } from "@bufbuild/protobuf";
import { type PriceReference, PriceReferenceSchema } from "@vandra/app";
import { t } from "../shared/messages.ts";

// A reference as a Select holds it: none, the publisher's, or a catalog
// provider's by id; a Select needs a value that is not empty.
export const noReference = "none";
const publisher = "publisher";
const catalogPrefix = "catalog:";

export function referenceValue(ref: PriceReference | undefined): string {
  switch (ref?.by.case) {
    case "publisher":
      return ref.by.value ? publisher : noReference;
    case "catalog":
      return ref.by.value ? catalogPrefix + ref.by.value : noReference;
  }
  return noReference;
}

// referenceOf is the reference a Select's value stands for; undefined
// for none.
export function referenceOf(value: string): PriceReference | undefined {
  if (value === publisher)
    return create(PriceReferenceSchema, { by: { case: "publisher", value: true } });
  if (value.startsWith(catalogPrefix) && value.length > catalogPrefix.length)
    return create(PriceReferenceSchema, {
      by: { case: "catalog", value: value.slice(catalogPrefix.length) },
    });
  return undefined;
}

// referenceItems are the references to choose from: none, the publisher's,
// and each catalog provider's, with the one held kept though the catalog
// no longer lists it.
export function referenceItems(
  catalogs: { id: string; name: string }[],
  held?: string,
): { value: string; label: string }[] {
  const items = [
    { value: noReference, label: t("prices.referenceNone") },
    { value: publisher, label: t("prices.referencePublisher") },
    ...catalogs.map((c) => ({ value: catalogPrefix + c.id, label: c.name || c.id })),
  ];
  if (held && !items.some((i) => i.value === held))
    items.push({ value: held, label: held.slice(catalogPrefix.length) });
  return items;
}
