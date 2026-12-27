import type { Request } from "@vandra/app";

type Permission = Extract<Request["kind"], { case: "permission" }>["value"];
export function permissionOptions(permission: Permission) {
  return permission.options.toReversed();
}
