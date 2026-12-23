import type { ComponentProps } from "react";
import { AgentRequestError } from "@/components/agent-request";
import { FieldError } from "@/components/ui/field";
import { useMasking } from "./Masked.tsx";
import { placeholder, privateText } from "./masking.ts";

export function PrivateError({ children, ...props }: ComponentProps<typeof FieldError>) {
  return <FieldError {...props}>{useMasking() ? placeholder : children}</FieldError>;
}

export function PrivateErrorText({ children }: { children: string }) {
  return privateText(children, useMasking());
}

export function PrivateRequestError({ children }: { children: string }) {
  return (
    <AgentRequestError>
      <PrivateErrorText>{children}</PrivateErrorText>
    </AgentRequestError>
  );
}
