import type { ComponentProps } from "react";
import { FieldError } from "@/components/ui/field";
import { useMasking } from "./Masked.tsx";

export function PrivateError({ children, ...props }: ComponentProps<typeof FieldError>) {
  return <FieldError {...props}>{useMasking() ? "***" : children}</FieldError>;
}
