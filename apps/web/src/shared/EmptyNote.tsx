import { Empty, EmptyHeader, EmptyTitle } from "@/components/ui/empty";

// EmptyNote says there is nothing to show where a list or a page would be.
export function EmptyNote({ label }: { label: string }) {
  return (
    <Empty>
      <EmptyHeader>
        <EmptyTitle>{label}</EmptyTitle>
      </EmptyHeader>
    </Empty>
  );
}
