import type { NodeModel } from "./nodeModels.ts";
import { useNotices } from "./notices.ts";

export function NodeNotices({
  model,
  node,
  viewing,
}: {
  model: NodeModel;
  node: string | undefined;
  viewing: string | undefined;
}) {
  useNotices(model.sessions, model.requests, viewing, node);
  return null;
}
