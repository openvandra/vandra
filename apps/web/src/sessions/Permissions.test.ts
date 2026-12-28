import { create } from "@bufbuild/protobuf";
import { AgentSchema, PermissionRisk } from "@vandra/app";
import { expect, it } from "vitest";
import { permissionOptionDescription, permissionPickerNotice } from "./Permissions.tsx";

it("scopes the next-message notice to agent-managed levels when Dangerous is offered", () => {
  const withDangerous = create(AgentSchema, {
    id: "codex",
    name: "Codex",
    livePermission: false,
    permissions: [
      { id: "ask", label: "Ask", description: "Ask before edits", risk: PermissionRisk.ASK },
      {
        id: "dangerous",
        label: "Dangerous",
        description: "Runs tools without asking.",
        risk: PermissionRisk.FULL,
      },
    ],
  });
  const withoutDangerous = create(AgentSchema, {
    id: "custom",
    name: "Custom",
    livePermission: false,
    permissions: [{ id: "ask", label: "Ask", description: "Ask", risk: PermissionRisk.ASK }],
  });
  const liveAgent = create(AgentSchema, {
    ...withDangerous,
    livePermission: true,
  });

  expect(permissionPickerNotice(withDangerous, false)).toBeUndefined();
  expect(permissionPickerNotice(liveAgent, true)).toBeUndefined();
  expect(permissionPickerNotice(withoutDangerous, true)).toBe(
    "Custom applies permission changes from the next message.",
  );
  expect(permissionPickerNotice(withDangerous, true)).toBe(
    "Codex applies other levels from the next message; Dangerous approves waiting tool requests immediately.",
  );

  const dangerous = withDangerous.permissions[1]!;
  const ask = withDangerous.permissions[0]!;
  expect(permissionOptionDescription(dangerous, "ask", true)).toBe(
    "Runs tools without asking. Approves waiting tool requests immediately.",
  );
  expect(permissionOptionDescription(dangerous, "dangerous", true)).toBe(
    "Runs tools without asking.",
  );
  expect(permissionOptionDescription(dangerous, "ask", false)).toBe("Runs tools without asking.");
  expect(permissionOptionDescription(ask, "ask", true)).toBe("Ask before edits");
});
