import { TodoList, type TodoListLabels } from "@/components/todo-list";
import { t } from "../shared/messages.ts";
import type { PlanStepNow } from "./model.ts";

// Plan is the agent's plan as it stands.
export function Plan({ steps }: { steps: PlanStepNow[] }) {
  return (
    <TodoList
      title={t("plan.title")}
      items={steps.map((s) => ({ id: s.key, title: s.text, status: s.status }))}
      labels={
        {
          done: (done, items) => t("plan.done", { done: String(done), items: String(items) }),
          status: {
            pending: t("plan.pending"),
            running: t("plan.running"),
            done: t("plan.doneStep"),
          },
        } satisfies TodoListLabels
      }
    />
  );
}
