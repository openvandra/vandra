import type { NodeIdentity } from "@vandra/app";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";

export function NodeLabel({ node }: { node: NodeIdentity }) {
  return (
    <span
      role="img"
      className="text-muted-foreground"
      aria-label={t("nodes.label", { name: node.name })}
    >
      <NodeName node={node} />
    </span>
  );
}

// NodeMark marks a project or conversation in a list as another Node's: its
// operating system's logo, its name on hover.
export function NodeMark({ node }: { node: NodeIdentity }) {
  const label = t("nodes.label", { name: node.name });
  return (
    <Tooltip>
      <TooltipTrigger render={<span role="img" aria-label={label} />}>
        <NodeIcon os={node.os} />
      </TooltipTrigger>
      <TooltipContent>{node.name}</TooltipContent>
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
      {node.name}
    </span>
  );
}
