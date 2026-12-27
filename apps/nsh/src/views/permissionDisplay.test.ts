import { create } from "@bufbuild/protobuf";
import { RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { permissionOptions } from "./permissionDisplay.ts";

test("permission presentation keeps option identities", () => {
  const request = create(RequestSchema, {
    kind: {
      case: "permission",
      value: {
        options: [
          { id: "allow", label: "Allow" },
          { id: "deny", label: "Deny" },
        ],
      },
    },
  });
  if (request.kind.case !== "permission") throw new Error("missing fixture");
  expect(permissionOptions(request.kind.value).map((option) => option.id)).toEqual([
    "deny",
    "allow",
  ]);
  expect(request.kind.value.options.map((option) => option.id)).toEqual(["allow", "deny"]);
});
