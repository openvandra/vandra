import type { NodeIdentity } from "@vandra/app";
import { ItemLink } from "@/components/ui/item";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { placeholder } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";

export function NodeLabel({ node }: { node: NodeIdentity }) {
  const masked = useMasking();
  return (
    <span
      role="img"
      className="text-muted-foreground"
      aria-label={t("nodes.label", { name: masked ? "***" : node.name })}
    >
      <NodeName node={node} />
    </span>
  );
}

// NodeMark marks a project or conversation in a list as another Node's: its
// operating system's logo, its name on hover.
export function NodeMark({ node }: { node: NodeIdentity }) {
  const name = useMasking() ? placeholder : node.name;
  const label = t("nodes.label", { name });
  return (
    <Tooltip>
      <TooltipTrigger render={<span role="img" aria-label={label} />}>
        <NodeIcon os={node.os} />
      </TooltipTrigger>
      <TooltipContent>{name}</TooltipContent>
    </Tooltip>
  );
}

// NodeName names another Node in a line of text: its icon and its name.
// Its box sits at the line's top: by its baseline, the icon's foot, it
// would lift the name above the text around it.
export function NodeName({ node }: { node: NodeIdentity }) {
  return (
    <span className="inline-flex items-center gap-1 align-top">
      <NodeIcon os={node.os} className="size-3.5" />
      <Masked value={node.name} />
    </span>
  );
}

// ItemLink covers the row. A separate reveal sits above it without
// consuming keyboard or pointer activation of the link itself.
export function MachineLink({ name, href, index }: { name: string; href: string; index: number }) {
  const masked = useMasking();
  return (
    <span className="min-w-0 truncate">
      <ItemLink
        href={href}
        aria-label={masked ? t("nodes.label", { name: `#${index + 1}` }) : undefined}
      >
        {!masked && name}
      </ItemLink>
      {masked && <Masked value={name} />}
    </span>
  );
}
