import { type Item, PlanStatus } from "@vandra/app";

export type PlanStep = {
  key: string;
  id: string;
  text: string;
  status: "pending" | "running" | "done";
};

export function plans(items: readonly Item[]): Map<string, PlanStep[]> {
  const result = new Map<string, PlanStep[]>();
  let current: PlanStep[] = [];
  const status = (value: PlanStatus) =>
    value === PlanStatus.PENDING
      ? "pending"
      : value === PlanStatus.IN_PROGRESS
        ? "running"
        : value === PlanStatus.COMPLETED
          ? "done"
          : undefined;
  for (const item of items) {
    if (item.kind.case !== "plan") continue;
    const change = item.kind.value;
    if (change.whole) {
      current = change.steps.map((step, index) => ({
        key: step.id || `${item.id}:${index}`,
        id: step.id,
        text: step.text,
        status: status(step.status) ?? "pending",
      }));
    } else {
      current = [...current];
      for (const step of change.steps) {
        const index = step.id ? current.findIndex((old) => old.id === step.id) : -1;
        if (step.status === PlanStatus.DELETED) {
          if (index >= 0) current.splice(index, 1);
        } else if (index >= 0) {
          const old = current[index]!;
          current[index] = {
            ...old,
            text: step.text || old.text,
            status: status(step.status) ?? old.status,
          };
        } else if (step.id && step.text) {
          current.push({
            key: step.id,
            id: step.id,
            text: step.text,
            status: status(step.status) ?? "pending",
          });
        }
      }
    }
    result.set(item.id, current);
  }
  return result;
}
