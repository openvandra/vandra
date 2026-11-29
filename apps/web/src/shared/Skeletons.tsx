import { Item, ItemContent, ItemGroup, ItemMedia } from "@/components/ui/item";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { Pending } from "./Pending.tsx";

const widths = ["w-2/5", "w-3/5", "w-1/3", "w-1/2"];

// ItemsSkeleton stands in for a list of items not yet told.
export function ItemsSkeleton({ rows = 3 }: { rows?: number }) {
  return (
    <Pending>
      <ItemGroup aria-hidden="true">
        {widths.slice(0, rows).map((width) => (
          <Item key={width} size="compact">
            <ItemMedia variant="icon">
              <Skeleton className="size-4 rounded-full" />
            </ItemMedia>
            <ItemContent>
              <SkeletonLine className={width} />
            </ItemContent>
          </Item>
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
        <div key={width} aria-hidden="true" className="grid gap-3">
          <SkeletonLine className={width} />
          <Skeleton className="h-9 w-full" />
        </div>
      ))}
    </Pending>
  );
}

const codeLines = ["w-1/3", "w-2/3", "w-1/2", "w-3/5", "w-2/5", "w-1/2", "w-1/4"];

// LinesSkeleton stands in for text or code not yet read.
export function LinesSkeleton() {
  return (
    <Pending className="flex flex-col gap-3 p-4">
      {codeLines.map((width, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: The lines are fixed.
        <SkeletonLine key={i} className={width} />
      ))}
    </Pending>
  );
}

// SkeletonLine is a line of text not yet here.
export function SkeletonLine({ className }: { className?: string }) {
  return (
    <Skeleton
      aria-hidden="true"
      // grid: mark
      className={cn("h-2.5 rounded-full", className)}
    />
  );
}
