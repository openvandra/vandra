import type { CommandOutcome } from "@bowl42/keywire/state";
import { useCallback } from "react";
import type { AppSidebarMove } from "@/components/agent-app/agent-app-sidebar";
import { toast } from "@/components/ui/toast";
import { t } from "../shared/messages.ts";
import {
  conversationPlaces,
  movedBefore,
  projectPlaces,
  type SidebarLists,
  unpinnedPlace,
} from "./arrange.ts";
import type { NodeModel } from "./nodeModels.ts";

type Lists = SidebarLists & { projects: { id: string }[] };

// Submit intents; the sidebar follows the state published by each Node.
export function useArrangement(models: Map<string, NodeModel>) {
  const tell = useCallback(
    async <T>(
      places: Map<string, T[]>,
      send: (model: NodeModel, places: T[]) => Promise<CommandOutcome>,
    ) => {
      try {
        const outcomes = await Promise.all(
          [...places].map(([key, list]) => {
            const model = models.get(key);
            return model ? send(model, list) : undefined;
          }),
        );
        const refused = outcomes.find((out) => out && !out.accepted);
        if (refused && !refused.accepted)
          toast.add({ title: t("sidebar.arrangeFailed"), description: refused.message });
      } catch {
        toast.add({ title: t("sidebar.arrangeFailed") });
      }
    },
    [models],
  );
  const arrange = useCallback(
    (move: AppSidebarMove, lists: Lists) => {
      if ("project" in move) {
        const order = movedBefore(
          lists.projects.map((p) => p.id),
          move.project,
          move.before,
          move.after,
        );
        void tell(projectPlaces(order), (model, list) => model.commands.arrangeProjects(list));
      } else {
        void tell(conversationPlaces(move, lists), (model, list) =>
          model.commands.arrangeSessions(list),
        );
      }
    },
    [tell],
  );
  const pin = useCallback(
    (id: string, pinned: boolean) => {
      const places = pinned
        ? new Map([[id.slice(0, 64), [{ sessionId: id.slice(65), pinned: true, rank: 0n }]]])
        : unpinnedPlace(id);
      void tell(places, (model, list) => model.commands.arrangeSessions(list));
    },
    [tell],
  );
  return { arrange, pin };
}
