import { describe, expect, it } from "vitest";
import {
  type ConfigSchema,
  configDefaults,
  configFieldLabel,
  configProblem,
  configurationChanged,
  removeConfigRow,
} from "./admissionForm.ts";

const schema: ConfigSchema = {
  type: "object",
  properties: {
    name: { type: "string", maxLength: 8 },
    on: { type: "boolean" },
    secret: { type: "string", maxLength: 16, secret: true },
  },
  required: ["name", "secret"],
};
it("identifies localized repeated fields by title and row", () => {
  const list: ConfigSchema = {
    type: "object",
    properties: {
      providers: {
        type: "array",
        maxItems: 8,
        items: {
          type: "object",
          properties: {
            secret: { type: "string", title: "Client secret", maxLength: 16, secret: true },
          },
        },
      },
    },
  };
  expect(configFieldLabel(list, "/providers/1/secret")).toEqual({ field: "Client secret", row: 2 });
});
describe("admission forms", () => {
  it("keeps stored secrets out of values and requires set or replacement", () => {
    expect(configDefaults(schema)).toEqual({ name: "", on: false });
    const form = { values: { name: "example", on: false }, secrets: {} };
    expect(configProblem(schema, form, {})).toBe("/secret");
    expect(
      configProblem(schema, { ...form, secrets: { "/secret": "" } }, { "/secret": true }, false),
    ).toBeUndefined();
    expect(
      configProblem(schema, { ...form, secrets: { "/secret": "x".repeat(17) } }, {}, false),
    ).toBe("/secret");
    expect(configProblem(schema, form, { "/secret": true })).toBeUndefined();
    expect(
      configProblem(schema, { ...form, secrets: { "/secret": "" } }, { "/secret": true }),
    ).toBe("/secret");
    expect(
      configProblem(
        schema,
        { ...form, values: { ...form.values, name: "密密密" } },
        { "/secret": true },
      ),
    ).toBe("/name");
  });
  it("diffs secret replacement and discards removed rows' edits", () => {
    expect(configurationChanged({ name: "a", on: true }, { on: true, name: "a" }, {})).toBe(false);
    expect(configurationChanged({ name: "a" }, { name: "a" }, { "/secret": "" })).toBe(true);
    expect(
      removeConfigRow(
        { "/providers/0/secret": "removed", "/providers/1/secret": "kept", "/other": "same" },
        "/providers",
        0,
      ),
    ).toEqual({ "/providers/0/secret": "kept", "/other": "same" });
  });
});
