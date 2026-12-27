import { Button } from "agentui/native";

const names: Record<string, string> = {
  "refresh:add": "an invitation",
  "refresh:pair": "a pairing link",
  "update:install": "installation",
  "update:auto": "automatic update settings",
  "update:check": "the update check",
  "lending:participation": "lending settings",
  "lending:offer": "the lending invitation",
  "exit:add": "the new Exit",
  rename: "the new name",
  lan: "LAN settings",
  https: "HTTPS settings",
  "password:save": "the password change",
  "password:clear": "password removal",
  relays: "relay settings",
  joining: "joining settings",
};
export function actionLabel(key: string) {
  if (names[key]) return names[key];
  if (key.startsWith("joining:")) return `changes to ${key.slice(8)}`;
  if (key.startsWith("create:")) return "the share link";
  const row = key.slice(key.lastIndexOf(":") + 1).slice(0, 8);
  if (key.startsWith("device:rename:")) return `renaming device ${row}`;
  if (key.startsWith("device:keep:")) return `keeping device ${row}`;
  if (key.startsWith("device:revoke:")) return `revoking device ${row}`;
  if (key.startsWith("provider:save:")) return `saving provider ${row}`;
  if (key.startsWith("provider:delete:")) return `deleting provider ${row}`;
  if (key.startsWith("join:")) return `accepting invitation ${row}`;
  if (key.startsWith("pairing:") || key.startsWith("review:")) {
    const decision = key.split(":")[1] === "allow" ? "allow" : "deny";
    return `${decision} ${key.startsWith("pairing:") ? "pairing" : "guest request"} ${row}`;
  }
  if (key.startsWith("lending:")) return `revoking grant ${row}`;
  if (key.startsWith("exit:")) return `removing Exit ${row}`;
  return key.startsWith("remove:") ? `removing share ${row}` : `revoking share ${row}`;
}

// A sent change may still be applied. Never promise to undo it.
export function StopWaiting(props: {
  actions?: ReadonlySet<string>;
  onStop: (key: string) => void;
}) {
  return (
    <Each of={Array.from(props.actions ?? [])} key={(action) => action}>
      {(action) => (
        <Button variant="outline" onPress={() => props.onStop(action())}>
          {`Stop waiting for ${actionLabel(action())}`}
        </Button>
      )}
    </Each>
  );
}
