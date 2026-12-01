import { create } from "@bufbuild/protobuf";
import { CatalogProviderSchema, ProviderProblemSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { choicesOf, dialectsOf, draftOf, loopbackHost, targetOf } from "./providerTarget.ts";

const problem = (p: Parameters<typeof create<typeof ProviderProblemSchema>>[1]) =>
  create(ProviderProblemSchema, p);

it("asks for what the Node says a target lacks, each once", () => {
  const choices = choicesOf([
    problem({ code: "ambiguous_target", reason: "site_choice", candidates: ["cn", "intl"] }),
    problem({
      code: "ambiguous_target",
      reason: "endpoint_choice",
      dialect: "openai.chat_completions",
      candidates: ["standard", "coding"],
    }),
    problem({
      code: "dialect_not_served",
      dialect: "anthropic.messages",
      endpoint: "coding_plan_anthropic",
    }),
    problem({ code: "missing_variable", name: "region", candidates: ["us", "eu"] }),
    problem({ code: "missing_variable", name: "workspace_id" }),
    problem({ code: "missing_variable", name: "workspace_id" }),
    problem({
      code: "official_endpoint",
      matches: [{ provider: "deepseek", endpoints: { "anthropic.messages": "anthropic" } }],
    }),
    problem({ code: "ambiguous_base", reason: "version_missing", message: "add /v1" }),
  ]);
  expect(choices.map((c) => c.kind)).toEqual([
    "site",
    "endpoint",
    "endpoint",
    "region",
    "variable",
    "catalog",
    "message",
  ]);
  expect(choices[2]).toEqual({
    kind: "endpoint",
    dialect: "anthropic.messages",
    candidates: ["coding_plan_anthropic"],
  });
});

it("uses a catalogued provider through the dialects its site serves that agents speak", () => {
  const catalog = create(CatalogProviderSchema, {
    id: "zhipu",
    sites: [
      { key: "cn", endpoints: [{ key: "anthropic", dialects: ["anthropic.messages"] }] },
      { key: "intl", endpoints: [{ key: "responses", dialects: ["openai.responses"] }] },
    ],
  });
  const wanted = ["openai.responses", "anthropic.messages", "openai.chat_completions"];
  const draft = draftOf(undefined, "zhipu");
  expect(dialectsOf(draft, catalog, wanted)).toEqual(["openai.responses", "anthropic.messages"]);
  if (draft.kind !== "catalog") throw new Error("not a catalog draft");
  expect(dialectsOf({ ...draft, site: "cn" }, catalog, wanted)).toEqual(["anthropic.messages"]);
  // One turned off stays off; a relay is offered every one.
  expect(dialectsOf({ ...draft, dialects: ["anthropic.messages"] }, catalog, wanted)).toEqual([
    "anthropic.messages",
  ]);
  expect(dialectsOf(draftOf(undefined), undefined, wanted)).toEqual(wanted);
});

it("sends no empty endpoint or variable", () => {
  const target = targetOf({
    kind: "catalog",
    provider: "alibaba",
    site: "intl",
    region: "",
    endpoints: { "anthropic.messages": "" },
    variables: { workspace_id: " ws-1 ", other: "" },
  });
  expect(target.target.case === "catalog" && target.target.value).toMatchObject({
    endpoints: {},
    variables: { workspace_id: "ws-1" },
  });
});

it("finds a relay's URL that names the machine it is used on", () => {
  const manual = (baseUrl: string) => ({ ...draftOf(undefined), baseUrl });
  expect(loopbackHost(manual("http://127.0.0.1:3425"))).toBe("127.0.0.1");
  expect(loopbackHost(manual("http://localhost:11434/v1"))).toBe("localhost");
  expect(loopbackHost(manual("http://[::1]:8080"))).toBe("[::1]");
  expect(loopbackHost(manual("https://relay.example/v1"))).toBeUndefined();
  expect(loopbackHost(manual("http://127.0.0.1.example"))).toBeUndefined();
  expect(loopbackHost(manual("not a url"))).toBeUndefined();
  expect(loopbackHost(draftOf(undefined, "deepseek"))).toBeUndefined();
});
