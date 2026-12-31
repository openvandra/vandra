import { PermissionRisk, type SharedSession } from "@vandra/app";
import {
  Button,
  DropdownMenu,
  DropdownMenuItem,
  Field,
  FieldDialog,
  FieldLabel,
  Input,
} from "agentui/native";
import { signal, View } from "nsh";
import type { NativeGuest } from "./client/guest.ts";
import { fitsTitle } from "./client/session-actions.ts";
import { VandraModelPicker } from "./views/VandraModelPicker.tsx";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";

export function GuestManagement(props: {
  guest: NativeGuest;
  view: SharedSession;
  blocked: boolean;
  phase?: "pending" | "uncertain" | "accepted" | "rejected";
  onError: (error: string) => void;
}) {
  const renaming = signal(false);
  const title = signal("");
  const session = () => props.view.session!;
  const act = (work: () => Promise<void>) => {
    props.onError("");
    void Promise.resolve()
      .then(work)
      .catch((cause) => props.onError(String(cause)));
  };
  const submitField = () => {
    const renamePhase = props.guest.commands.get(props.guest.id, "manage", "rename")?.phase;
    if (renamePhase === "pending" || renamePhase === "uncertain" || !fitsTitle(title().trim()))
      return;
    const nextTitle = title().trim();
    act(() =>
      props.guest.rename(nextTitle).then(() => {
        if (renaming()) renaming.set(false);
        else props.onError(`Renamed conversation to ${nextTitle}.`);
      }),
    );
  };

  return (
    <View class="flex-row items-center gap-2">
      <VandraModelPicker
        agent={props.view.agent}
        providers={props.view.providers}
        value={{
          provider: session().provider,
          model: session().model,
          effort: session().effort,
        }}
        accountLocked={Boolean(props.view.agent?.agentAccounts)}
        disabled={props.blocked}
        onValueChange={(choice) => {
          if (props.view.agent?.agentAccounts && choice.provider !== session().provider) return;
          act(() => props.guest.setModel(choice));
        }}
      />
      <If when={props.view.agent?.permissions.length}>
        <WorkspaceChoice
          title="Permissions"
          chevron={false}
          disabled={props.blocked}
          items={
            props.view.agent?.permissions.map((level) => ({
              value: level.id,
              label: level.label || level.id,
              description: level.description,
              tone: level.risk === PermissionRisk.FULL ? ("destructive" as const) : undefined,
              icon: "Shield01" as const,
            })) ?? []
          }
          value={session().permission}
          onValueChange={(level) => act(() => props.guest.setPermission(level))}
        />
      </If>
      <DropdownMenu
        trigger={
          <Button variant="ghost" disabled={props.blocked}>
            More
          </Button>
        }
      >
        <DropdownMenuItem
          onPress={() => {
            title.set(session().title);
            renaming.set(true);
          }}
        >
          Rename
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={!props.view.agent?.compact}
          onPress={() => act(() => props.guest.compact())}
        >
          Compact conversation
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={props.view.running}
          onPress={() => act(() => props.guest.archive())}
        >
          Archive
        </DropdownMenuItem>
      </DropdownMenu>
      <FieldDialog
        title="Rename conversation"
        open={renaming()}
        onOpenChange={({ open: next }) => renaming.set(next)}
        labels={{ save: "Save", cancel: "Cancel" }}
        pending={props.guest.commands.get(props.guest.id, "manage", "rename")?.phase === "pending"}
        canSave={
          !["pending", "uncertain"].includes(
            props.guest.commands.get(props.guest.id, "manage", "rename")?.phase ?? "",
          ) && fitsTitle(title().trim())
        }
        onSave={submitField}
      >
        <If when={renaming()}>
          <Field>
            <FieldLabel text="Title" />
            <Input
              testID="guest-title"
              value={title()}
              onValueChange={(event) => title.set(event.value)}
              onSubmit={submitField}
            />
            <If
              when={
                props.guest.commands.get(props.guest.id, "manage", "rename")?.phase === "uncertain"
              }
            >
              <View class="flex-row gap-2">
                <Button
                  onPress={() =>
                    act(async () => {
                      await props.guest.check("manage");
                      if (
                        props.guest.commands.get(props.guest.id, "manage", "rename")?.phase ===
                        "accepted"
                      )
                        renaming.set(false);
                    })
                  }
                >
                  Check again
                </Button>
                <Button variant="ghost" onPress={() => props.guest.abandon("manage")}>
                  Dismiss
                </Button>
              </View>
            </If>
          </Field>
        </If>
      </FieldDialog>
    </View>
  );
}
