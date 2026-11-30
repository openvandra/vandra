import type { CommandOutcome } from "@bowl42/keywire/state";
import { useCallback, useEffect, useState } from "react";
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
import type { Placed } from "./nodeProjects.tsx";

// settleMs is how long a move shows before its Nodes say it, at most.
const settleMs = 15_000;

type Lists = SidebarLists & { projects: { id: string }[] };

// useArrangement keeps where the user puts the sidebar's rows: it tells
// each Node of its own, and shows a move as made until they say it
// (placed, projectRanks, for nodeProjects), or refuse it.
export function useArrangement(models: Map<string, NodeModel>) {
  const [placed, setPlaced] = useState<ReadonlyMap<string, Placed>>(new Map());
  const [projectRanks, setProjectRanks] = useState<ReadonlyMap<string, bigint>>(new Map());
  // A move the Nodes now say shows as they do.
  useEffect(() => {
    const row = (id: string) =>
      models.get(id.slice(0, 64))?.sessions.find((s) => s.id === id.slice(65));
    setPlaced((now) => settled(now, row));
    const rank = (id: string) =>
      models.get(id.slice(0, 64))?.projects.find((p) => p.path === id.slice(65))?.rank;
    setProjectRanks((now) => settledProjects(now, rank));
  }, [models]);

  // Told to the Nodes, a move shows until each says it, or for a while.
  const tell = useCallback(
    async (
      places: Map<string, unknown[]>,
      send: (model: NodeModel, places: never[]) => Promise<CommandOutcome>,
      undo: () => void,
    ) => {
      const outs = await Promise.all(
        [...places].map(([key, list]) => {
          const model = models.get(key);
          return model ? send(model, list as never[]) : Promise.resolve(undefined);
        }),
      );
      const refused = outs.find((out) => out && !out.accepted);
      if (refused && !refused.accepted) {
        undo();
        toast.add({ title: t("sidebar.arrangeFailed"), description: refused.message });
      }
    },
    [models],
  );

  const placeSessions = useCallback(
    (places: Map<string, { sessionId: string; pinned: boolean; rank: bigint }[]>) => {
      const moved = new Map<string, Placed>(
        [...places].flatMap(([key, list]) =>
          list.map((p): [string, Placed] => [
            `${key}:${p.sessionId}`,
            { pinned: p.pinned, rank: p.rank },
          ]),
        ),
      );
      setPlaced((now) => new Map([...now, ...moved]));
      const undo = () => setPlaced((now) => new Map([...now].filter(([id]) => !moved.has(id))));
      setTimeout(undo, settleMs);
      void tell(places, (model, list) => model.commands.arrangeSessions(list), undo);
    },
    [tell],
  );

  // arrange keeps a move the sidebar made, by its lists as they showed.
  const arrange = useCallback(
    (move: AppSidebarMove, lists: Lists) => {
      if ("project" in move) {
        const order = movedBefore(
          lists.projects.map((p) => p.id),
          move.project,
          move.before,
          move.after,
        );
        const places = projectPlaces(order);
        const ranks = new Map(order.map((id, i) => [id, BigInt(i + 1)]));
        setProjectRanks((now) => new Map([...now, ...ranks]));
        const undo = () =>
          setProjectRanks((now) => new Map([...now].filter(([id]) => !ranks.has(id))));
        setTimeout(undo, settleMs);
        void tell(places, (model, list) => model.commands.arrangeProjects(list), undo);
        return;
      }
      placeSessions(conversationPlaces(move, lists));
    },
    [placeSessions, tell],
  );

  // pin pins a conversation at the top of the pinned, or takes it out to
  // the top of its own list.
  const pin = useCallback(
    (id: string, pinned: boolean) => {
      const key = id.slice(0, 64);
      placeSessions(
        pinned
          ? new Map([[key, [{ sessionId: id.slice(65), pinned: true, rank: 0n }]]])
          : unpinnedPlace(id),
      );
    },
    [placeSessions],
  );

  return { placed, projectRanks, arrange, pin };
}

// settled drops the moves the Nodes now say, by the row of each: one gone
// is dropped too.
export function settled(
  placed: ReadonlyMap<string, Placed>,
  row: (id: string) => Placed | undefined,
): ReadonlyMap<string, Placed> {
  const left = [...placed].filter(([id, p]) => {
    const now = row(id);
    return now !== undefined && (now.pinned !== p.pinned || now.rank !== p.rank);
  });
  return left.length === placed.size ? placed : new Map(left);
}

// settledProjects is settled for projects' ranks, by each one's rank as its
// Node keeps it (none for one it has no row of yet).
export function settledProjects(
  ranks: ReadonlyMap<string, bigint>,
  rank: (id: string) => bigint | undefined,
): ReadonlyMap<string, bigint> {
  const left = [...ranks].filter(([id, r]) => rank(id) !== r);
  return left.length === ranks.size ? ranks : new Map(left);
}
