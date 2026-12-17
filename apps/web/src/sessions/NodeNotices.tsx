import type { NodeModel } from "./nodeModels.ts";
import { useNotices } from "./notices.ts";

export function NodeNotices({
  model,
  links,
  node,
  viewing,
}: {
  model: NodeModel;
  links: boolean;
  node: string | undefined;
  viewing: string | undefined;
}) {
  useNotices(model.client, model.sessions, viewing, node, links);
  return null;
}
