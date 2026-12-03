import { FieldSkeleton, ItemSkeleton, SkeletonLines } from "@/components/skeleton-layouts";
import { ItemGroup } from "@/components/ui/item";
import { Pending } from "./Pending.tsx";

const widths = ["w-2/5", "w-3/5", "w-1/3", "w-1/2"];

// ItemsSkeleton stands in for a list of items not yet told.
export function ItemsSkeleton({ rows = 3 }: { rows?: number }) {
  return (
    <Pending>
      <ItemGroup aria-hidden="true">
        {widths.slice(0, rows).map((width) => (
          <ItemSkeleton key={width} size="compact" media="icon" title={width} />
        ))}
      </ItemGroup>
    </Pending>
  );
}

// FieldsSkeleton stands in for a form whose values are not yet told.
export function FieldsSkeleton({ fields = 1 }: { fields?: number }) {
  return (
    <Pending className="grid gap-6">
      {widths.slice(0, fields).map((width) => (
        <FieldSkeleton key={width} label={width} />
      ))}
    </Pending>
  );
}

const codeLines = ["w-1/3", "w-2/3", "w-1/2", "w-3/5", "w-2/5", "w-1/2", "w-1/4"];

// LinesSkeleton stands in for text or code not yet read.
export function LinesSkeleton() {
  return (
    <Pending className="flex flex-col gap-3 p-4">
      <SkeletonLines widths={codeLines} />
    </Pending>
  );
}
