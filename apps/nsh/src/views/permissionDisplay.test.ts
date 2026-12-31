import { create } from "@bufbuild/protobuf";
import { RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { permissionOptions } from "./permissionDisplay.ts";

test("permission presentation preserves option order and does not mutate request", () => {
  const request = create(RequestSchema, {
    kind: {
      case: "permission",
      value: {
        options: [
          { id: "allow", label: "Allow" },
          { id: "always", label: "Always allow" },
          { id: "deny", label: "Deny" },
        ],
      },
    },
  });
  if (request.kind.case !== "permission") throw new Error("missing fixture");
  const presented = permissionOptions(request.kind.value);
  expect(presented.map((option) => option.id)).toEqual(["allow", "always", "deny"]);
  expect(presented).not.toBe(request.kind.value.options);
});
