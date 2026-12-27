import { create } from "@bufbuild/protobuf";
import { ItemSchema, PlanStatus } from "@vandra/app";
import { expect, test } from "nsh/test";
import { plans } from "./plan.ts";

test("plan changes preserve unspecified fields and delete only the named step", () => {
  const whole = create(ItemSchema, {
    id: "one",
    kind: {
      case: "plan",
      value: {
        whole: true,
        steps: [
          { id: "a", text: "Read", status: PlanStatus.PENDING },
          { id: "b", text: "Write", status: PlanStatus.PENDING },
        ],
      },
    },
  });
  const update = create(ItemSchema, {
    id: "two",
    kind: {
      case: "plan",
      value: {
        steps: [
          { id: "a", status: PlanStatus.COMPLETED },
          { id: "b", status: PlanStatus.DELETED },
        ],
      },
    },
  });
  const projected = plans([whole, update]);
  expect(projected.get("one")?.length).toBe(2);
  expect(projected.get("two")?.map((step) => [step.text, step.status])).toEqual([["Read", "done"]]);
});
