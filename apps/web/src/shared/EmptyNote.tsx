import type { ReactNode } from "react";
import { Empty, EmptyContent, EmptyHeader, EmptyTitle } from "@/components/ui/empty";

// EmptyNote says there is nothing to show where a list or a page would
// be, with what can be done about it.
export function EmptyNote({ label, children }: { label: ReactNode; children?: ReactNode }) {
  return (
    <Empty>
      <EmptyHeader>
        <EmptyTitle>{label}</EmptyTitle>
      </EmptyHeader>
      {children && <EmptyContent>{children}</EmptyContent>}
    </Empty>
  );
}
