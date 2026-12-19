import type { ComponentProps } from "react";
import { CopyButton } from "@/components/copy-button";
import { useMasking } from "./Masked.tsx";

export function PrivateCopy(props: ComponentProps<typeof CopyButton>) {
  return useMasking() ? <CopyButton {...props} value="***" /> : <CopyButton {...props} />;
}
