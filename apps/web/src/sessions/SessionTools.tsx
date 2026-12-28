import { BrainIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Agent, Provider, Session, SessionUsage as Usage } from "@vandra/app";
import { Fragment, useContext, useState } from "react";
import {
  ComposerOptions,
  ComposerOptionsFold,
  ComposerOptionsItem,
  ComposerPinned,
} from "@/components/composer";
import { InputGroupSheetContext } from "@/components/ui/input-group";
import { UsageMeterGraphic } from "@/components/usage-meter";
import { useTouchFirst } from "@/hooks/use-touch-first";
import { t } from "../shared/messages.ts";
import { bridgeModel, bridgeOf } from "./bridge.ts";
import { effortName, type ModelChoice, ModelPicker } from "./ModelPicker.tsx";
import type { ModelChange } from "./modelChoice.ts";
import { levelIcon, levelName, PermissionPicker } from "./Permissions.tsx";
import { type Said, touchSessionBase } from "./pickerDone.ts";
import { noPlanLimits, type PlanLimits } from "./planLimits.ts";
import { contextText, SessionUsage, shown } from "./SessionUsage.tsx";
import { share } from "./usage.ts";
import { useBridging } from "./useBridging.ts";

type Opened = "options" | "model" | "level" | "usage";

// SessionTools are the composer's tools: the agent's model, its
// permissions and, in a session, how full its context is. Where the
// toolbar is narrow, the model keeps its place and the rest fold behind an
// options button, whose rows open them. On one line, all are rows of the
// add button's sheet; on two rows, the model and the context stay in
// sight beside it.
export function SessionTools({
  node,
  agent,
  providers,
  limits = noPlanLimits,
  choice,
  onChoiceChange,
  level,
  onLevelChange,
  running = false,
  context,
  modelOpen,
  onModelOpenChange,
  canSwitchAccount = true,
  switching = false,
}: {
  modelOpen?: boolean;
  onModelOpenChange?: (open: boolean) => void;
  canSwitchAccount?: boolean;
  switching?: boolean;
  // node is the key of the Node the session is on, to bridge from.
  node?: string | undefined;
  agent: Agent | undefined;
  providers: Provider[];
  limits?: PlanLimits;
  choice: ModelChoice;
  onChoiceChange: (choice: ModelChange) => void;
  level: string;
  onLevelChange: (level: string) => void;
  running?: boolean;
  // context is a session's usage, shown with a way to compact it.
  context?: { usage: Usage | undefined; session: Session; onCompact: () => void };
}) {
  const [opened, setOpened] = useState<Opened | null>(null);
  const touch = useTouchFirst();
  const editing = touch && (modelOpen ?? opened === "model");
  const [previous, setPrevious] = useState<Said>();
  const base = touchSessionBase(
    previous,
    editing && agent ? { agent: agent.id, choice } : undefined,
  );
  if (base !== previous) setPrevious(base);
  const opener = (name: Opened) => ({
    open: opened === name,
    onOpenChange: (next: boolean) => setOpened((now) => (next ? name : now === name ? null : now)),
  });
  const bridging = useBridging(node);
  const bridge = bridgeOf(providers, choice.provider);
  const model = bridge && bridgeModel(bridging?.machines ?? [], bridge, choice.model);
  const chosenEffort = model?.efforts.find((e) => e.id === (choice.effort || model.defaultEffort));
  const effort = bridge
    ? model?.efforts.length
      ? chosenEffort?.name || chosenEffort?.id || t("model.default")
      : ""
    : agent
      ? effortName(agent, providers, choice)
      : "";
  const levels = agent && agent.permissions.length > 0;
  const usage = shown(context?.usage) ? context.usage : undefined;
  const rows = [
    levels && (
      <ComposerOptionsItem
        key="level"
        icon={levelIcon}
        value={levelName(agent, level)}
        onClick={() => setOpened("level")}
      >
        {t("permission.label")}
      </ComposerOptionsItem>
    ),
    effort && (
      <ComposerOptionsItem
        key="effort"
        icon={<HugeiconsIcon icon={BrainIcon} strokeWidth={2} />}
        value={effort}
        onClick={() => {
          setOpened("model");
          onModelOpenChange?.(true);
        }}
      >
        {t("model.effort")}
      </ComposerOptionsItem>
    ),
  ].filter(Boolean);
  // With nothing to fold, nothing is.
  const Fold = rows.length > 0 ? ComposerOptionsFold : Fragment;
  const started = Boolean(
    context?.session && (context.session.native !== "" || context.session.turns > 0n),
  );
  const accountLocked = Boolean(
    agent?.agentAccounts && (!canSwitchAccount || (started && !agent.agentAccountSwitch)),
  );
  return (
    <>
      <ComposerPinned>
        <ModelPicker
          node={node}
          agent={agent}
          providers={providers}
          limits={limits}
          value={base?.choice ?? choice}
          onValueChange={onChoiceChange}
          onEffortOnly={onChoiceChange}
          accountLocked={accountLocked}
          switching={switching}
          {...opener("model")}
          {...(modelOpen !== undefined ? { open: modelOpen, onOpenChange: onModelOpenChange } : {})}
        />
      </ComposerPinned>
      <Fold>
        <PermissionPicker
          agent={agent}
          value={level}
          onValueChange={onLevelChange}
          running={running}
          {...opener("level")}
        />
      </Fold>
      {/* Takes the toolbar's free space, so the context ends by the send
          button; never narrower than it is, or its meter ran over the
          model's name on a narrow phone, which shrinks instead. */}
      <ComposerPinned>
        <div className="flex flex-1 items-center justify-end gap-0.5 max-sm:gap-0">
          {context && usage && (
            <ContextMeter
              usage={usage}
              session={context.session}
              agent={agent}
              onCompact={context.onCompact}
              onOpen={() => setOpened("usage")}
              {...opener("usage")}
            />
          )}
        </div>
      </ComposerPinned>
      {rows.length > 0 && (
        <ComposerOptions label={t("composer.options")} {...opener("options")}>
          {rows}
        </ComposerOptions>
      )}
    </>
  );
}

// ContextMeter says how full the context is, in sight wherever the toolbar
// is: narrow, its meter and share, the words folded. On one line, out of
// sight with the rest, a row of the add button's sheet opens it.
function ContextMeter({
  usage,
  onOpen,
  ...props
}: Parameters<typeof SessionUsage>[0] & { onOpen: () => void }) {
  const line = useContext(InputGroupSheetContext) !== null;
  return (
    <>
      {line && (
        <ComposerOptions>
          <ComposerOptionsItem
            icon={<UsageMeterGraphic value={(share(usage.context, usage.window) ?? 0) * 100} />}
            value={contextText(usage)}
            onClick={onOpen}
          >
            {t("usage.context")}
          </ComposerOptionsItem>
        </ComposerOptions>
      )}
      <ComposerOptionsFold keep>
        <SessionUsage usage={usage} {...props} />
      </ComposerOptionsFold>
    </>
  );
}
