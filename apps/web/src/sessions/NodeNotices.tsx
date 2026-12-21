import type { NodeModel } from "./nodeModels.ts";
import { useNotices } from "./notices.ts";

export function NodeNotices({
  model,
  links,
  node,
  primary,
  viewing,
}: {
  model: NodeModel;
  node: string;
  primary: boolean;
  links: boolean;
  viewing: string | undefined;
}) {
  useNotices(model.client, model.sessions, viewing, node, primary, links);
  return null;
}
