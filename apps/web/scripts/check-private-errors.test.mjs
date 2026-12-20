import { expect, it } from "vitest";
import { unsafeLines } from "./check-private-errors.mjs";

it("rejects raw errors in content, attributes and toasts, including aliased imports", () => {
  for (const source of [
    'import { FieldError as Warning } from "@/components/ui/field";',
    "<AgentRequestError>{detail}</AgentRequestError>",
    "<p>{lan?.error || error}</p>",
    "<span>{ok ? null : response.message}</span>",
    "<div title={errors[id]} />",
    '<p>{t("failed", { error: reply.error })}</p>',
    '<p>{data?.["message"]}</p>',
    "toast.add({ title: String(err) })",
    'import { FolderPickerPanel } from "@/components/folder-picker";',
  ])
    expect(unsafeLines(source)).toEqual([1]);
});

it("allows controls and protected values but checks attributes independently", () => {
  expect(unsafeLines("<>{error && <PrivateError>{error}</PrivateError>}</>")).toEqual([]);
  expect(unsafeLines("<span title={privateText(result.message, masked)} />")).toEqual([]);
  expect(unsafeLines("<PrivateError title={error}>{error}</PrivateError>")).toEqual([1]);
});
