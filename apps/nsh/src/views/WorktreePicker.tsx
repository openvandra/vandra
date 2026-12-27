import { Button, Field, FieldError, FieldLabel, Input } from "agentui/native";
import { View } from "nsh";
import { sharedText, t } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function worktreeBranchValid(branch: string) {
  return branch.length <= 4096 && !/\s/.test(branch);
}
export type WorktreeChoice = { fresh: boolean; branch: string; from: string };
export function WorktreePicker(props: {
  checkout: { path: string; branch: string };
  branches: readonly string[];
  value: WorktreeChoice;
  placeholder?: string;
  disabled?: boolean;
  error?: string;
  partial?: boolean;
  onChange: (value: WorktreeChoice) => void;
  onRetry?: () => void;
}) {
  const bases = () => [...new Set(props.branches.filter(Boolean))];
  return (
    <View class="gap-2">
      <WorkspaceChoice
        title={sharedText("draft.checkout")}
        items={[
          { value: "own", label: props.checkout.branch || sharedText("draft.detached") },
          { value: "new", label: sharedText("draft.newWorktree") },
        ]}
        value={props.value.fresh ? "new" : "own"}
        disabled={props.disabled}
        onValueChange={(value) => props.onChange({ ...props.value, fresh: value === "new" })}
      />
      <If when={props.value.fresh}>
        <Field>
          <FieldLabel text={sharedText("draft.branchName")} />
          <Input
            accessibilityLabel={sharedText("draft.branchName")}
            value={props.value.branch}
            placeholder={props.placeholder}
            disabled={props.disabled}
            onValueChange={(event) =>
              props.onChange({ ...props.value, branch: event.value.slice(0, 4097) })
            }
          />
          <If when={props.value.branch.length > 4096}>
            <FieldError>{t("draft.branchLong")}</FieldError>
          </If>
          <If when={/\s/.test(props.value.branch)}>
            <FieldError>{sharedText("draft.branchSpaces")}</FieldError>
          </If>
        </Field>
        <If when={bases().length > 0}>
          <WorkspaceChoice
            title={sharedText("draft.from")}
            items={bases().map((branch) => ({ value: branch, label: branch }))}
            value={props.value.from || null}
            disabled={props.disabled}
            onValueChange={(from) => props.onChange({ ...props.value, from })}
          />
        </If>
      </If>
      <If when={props.error}>
        <FieldError>{props.error ?? ""}</FieldError>
      </If>
      <If when={props.error && props.onRetry}>
        <Button variant="outline" onPress={() => props.onRetry?.()}>
          {sharedText("draft.retry")}
        </Button>
      </If>
      <If when={props.partial}>
        <FieldError>{sharedText("draft.checkoutsPartial")}</FieldError>
      </If>
    </View>
  );
}
