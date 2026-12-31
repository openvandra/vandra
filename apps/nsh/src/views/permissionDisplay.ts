import type { Request } from "@vandra/app";

type Permission = Extract<Request["kind"], { case: "permission" }>["value"];

/**
 * Permission choices ordered top-to-bottom as the agent proposed them:
 * the suggested/primary option first, down to secondary scopes and rejection.
 */
export function permissionOptions(permission: Permission) {
  return permission.options.slice();
}
