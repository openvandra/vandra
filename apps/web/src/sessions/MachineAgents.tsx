import {
  ArrowDown01Icon,
  CommandLineIcon,
  Copy01Icon,
  Folder01Icon,
  LinkSquare02Icon,
  Login03Icon,
  MoreHorizontalIcon,
  PlusSignIcon,
  RefreshIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import {
  AgentPhase,
  addAgent,
  cancelAgentOperation,
  configureAgent,
  installAgent,
  newOperationId,
  refreshAgents,
  removeAgent,
  updateAgent,
} from "@vandra/app";
import { type ReactNode, useContext, useEffect, useState } from "react";
import { CodeReadout } from "@/components/code-readout";
import { StatusMark } from "@/components/status-mark";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemGroupLabel,
  ItemLink,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { Progress } from "@/components/ui/progress";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Masked, MaskedText, useMasking } from "../shared/Masked.tsx";
import { copyPrivateText, privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { PrivateError } from "../shared/PrivateError.tsx";
import { ItemsSkeleton } from "../shared/Skeletons.tsx";
import { CustomAgentDialog, ProgramPathDialog } from "./AgentDialogs.tsx";
import { AntigravityMode } from "./AntigravitySettings.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { Facts } from "./Facts.tsx";
import {
  type AddableRecipe,
  type AgentAction,
  type AgentLine,
  addable,
  customAgentId,
  foundName,
  phaseProgress,
} from "./machineAgents.ts";
import { networkAntigravity } from "./nodeModels.ts";
import { type SignInState, useAgentSignIn } from "./useAgentSignIn.ts";
import { BridgeNodes } from "./useBridging.ts";
import { useMachineAgents } from "./useMachineAgents.ts";

type Dialog = { kind: "path"; line: AgentLine } | { kind: "custom"; acp: boolean } | undefined;

// MachineAgents are a Node's agents: each one's version, how it was
// installed and its account, and the one thing to do next.
export function MachineAgents({ client }: { client: Remote }) {
  const managed = useMachineAgents(client);
  const signIn = useAgentSignIn(client);
  const [open, setOpen] = useState<string>();
  const [dialog, setDialog] = useState<Dialog>();
  const [errors, setErrors] = useState<Record<string, string>>({});
  const { models } = useContext(BridgeNodes);
  // run sends an intent; what comes of it shows in the Node's rows, and
  // a refusal under the row it was for.
  const run = async (id: string, intent: Promise<CommandOutcome>) => {
    setErrors(({ [id]: _, ...rest }) => rest);
    let message: string | undefined;
    try {
      const out = await intent;
      if (!out.accepted) message = out.message || out.code;
    } catch (e) {
      message = e instanceof Error ? e.message : String(e);
    }
    if (message) setErrors((all) => ({ ...all, [id]: message }));
  };
  if (!managed)
    return (
      <ItemGroup>
        <ItemGroupLabel render={(props) => <h2 {...props} />}>{t("agents.title")}</ItemGroupLabel>
        <ItemsSkeleton rows={3} />
      </ItemGroup>
    );
  const act = (line: AgentLine, action: AgentAction) => {
    const expectedRevision = line.revision;
    switch (action.kind) {
      case "cancel":
        return void run(line.id, cancelAgentOperation(client, action.operation));
      case "update":
        return void run(
          line.id,
          updateAgent(client, {
            operationId: newOperationId(),
            agent: line.id,
            expectedRevision,
            installation: action.installation,
          }),
        );
      case "install":
        return void run(
          line.id,
          installAgent(client, {
            operationId: newOperationId(),
            agent: line.id,
            expectedRevision,
            method: action.method,
            userPrefix: action.userPrefix,
          }),
        );
      case "signIn":
        return void signIn.start(line.id);
      case "choosePath":
        return setDialog({ kind: "path", line });
    }
  };
  const configure = (line: AgentLine, change: Parameters<typeof configureAgent>[1]) =>
    void run(
      line.id,
      configureAgent(client, { ...change, id: line.id, expectedRevision: line.revision }),
    );
  const taken = [...managed.configs.map((c) => c.id), ...managed.catalog.map((r) => r.id)];
  return (
    <>
      <ItemGroup columns={4}>
        <ItemGroupLabel render={(props) => <h2 {...props} />}>{t("agents.title")}</ItemGroupLabel>
        {managed.lines.map((line) => (
          <AgentRow
            key={line.id}
            line={line}
            open={open === line.id}
            onToggle={() => setOpen(open === line.id ? undefined : line.id)}
            onAct={(action) => act(line, action)}
            onConfigure={(change) => configure(line, change)}
            onRefresh={() => void run(line.id, refreshAgents(client, line.id))}
            onRemove={() =>
              void run(
                line.id,
                removeAgent(client, { id: line.id, expectedRevision: line.revision }),
              )
            }
            onAnotherPath={() => setDialog({ kind: "path", line })}
            antigravity={
              antigravityAgent(line) && (
                <AntigravityMode
                  client={client}
                  held={networkAntigravity(models.values())}
                  id={`antigravity-mode-${line.id}`}
                />
              )
            }
            signIn={signIn.state?.agent === line.id ? signIn.state : undefined}
            onSignInCancel={signIn.cancel}
            error={errors[line.id]}
          />
        ))}
        <AddAgentMenu
          recipes={addable(managed.catalog, managed.configs)}
          onRecipe={(r) =>
            void run(
              "+",
              addAgent(client, {
                id: r.agentId,
                name: r.name,
                source: { case: "recipe", value: r.id },
                enabled: true,
              }),
            )
          }
          onCustom={(acp) => setDialog({ kind: "custom", acp })}
        />
        {errors["+"] && <PrivateError className="col-span-full">{errors["+"]}</PrivateError>}
      </ItemGroup>
      {dialog?.kind === "path" && (
        <ProgramPathDialog
          initial={dialog.line.current?.path ?? ""}
          onClose={() => setDialog(undefined)}
          onChoose={(path) => {
            setDialog(undefined);
            configure(dialog.line, { path });
          }}
        />
      )}
      {dialog?.kind === "custom" && (
        <CustomAgentDialog
          acp={dialog.acp}
          onClose={() => setDialog(undefined)}
          onAdd={({ name, executable, args }) => {
            setDialog(undefined);
            void run(
              "+",
              addAgent(client, {
                id: customAgentId(name, taken),
                name,
                source: { case: "custom", value: { executable, args, acp: dialog.acp } },
                enabled: true,
              }),
            );
          }}
        />
      )}
    </>
  );
}

const actionLabel = (a: AgentAction) => {
  switch (a.kind) {
    case "cancel":
      return t("dialog.cancel");
    case "update":
      return t("agents.update");
    case "install":
      return a.userPrefix ? t("agents.installUser") : t("agents.install");
    case "signIn":
      return t("agents.signIn");
    case "choosePath":
      return t("agents.choosePath");
  }
};

function Version({ line }: { line: AgentLine }) {
  if (!line.latest) return <>{line.version}</>;
  return (
    <span>
      {line.version} <span aria-hidden>→</span>{" "}
      <span className="text-foreground">{line.latest}</span>
    </span>
  );
}

// The Network's Antigravity mode belongs to both of its agents: the one
// that runs in a terminal and the one over ACP.
const antigravityAgent = (line: AgentLine) =>
  line.recipe?.id === "agy" || line.recipe?.id === "agy-acp";

function AgentRow({
  line,
  open,
  onToggle,
  onAct,
  onConfigure,
  onRefresh,
  onRemove,
  onAnotherPath,
  antigravity,
  signIn,
  onSignInCancel,
  error,
}: {
  line: AgentLine;
  open: boolean;
  onToggle: () => void;
  onAct: (action: AgentAction) => void;
  onConfigure: (change: { enabled?: boolean; installation?: string }) => void;
  onRefresh: () => void;
  onRemove: () => void;
  onAnotherPath: () => void;
  antigravity: ReactNode;
  signIn: SignInState;
  onSignInCancel: () => void;
  error: string | undefined;
}) {
  const masked = useMasking();
  const { action, operation } = line;
  // The account, or else what stands in the agent's way.
  const said =
    line.account ||
    (masked
      ? "***"
      : line.status.tone === "destructive" || line.status.tone === "neutral"
        ? line.status.label
        : line.note);
  // A phone's second line: under a progress bar, the version alone.
  const phoneSaid = operation ? "" : said;
  const versioned = !!(line.version || line.latest);
  return (
    <>
      <Item role="listitem" size="compact" data-slot="machine-agent" data-agent={line.id}>
        <ItemMedia variant="icon" className="text-muted-foreground">
          {agentIcon(line.recipe?.id ?? line.id)}
        </ItemMedia>
        <ItemContent className="min-w-0">
          <ItemTitle>
            <ItemLink
              render={<button type="button" aria-expanded={open} />}
              className="truncate"
              onClick={onToggle}
            >
              {line.name}
            </ItemLink>
          </ItemTitle>
          {operation?.phase === AgentPhase.WAITING && operation.wait && (
            <ItemDescription className="line-clamp-none wrap-anywhere">
              {privateText(line.status.label, masked)}
            </ItemDescription>
          )}
          {operation && (
            <Progress
              value={phaseProgress(operation.phase)}
              aria-label={privateText(line.status.label, masked)}
              className="w-full"
            />
          )}
          {/* On a phone, the facts the columns hold elsewhere: beside the
              name, a version took the room the name needed. */}
          {(phoneSaid || versioned) && (
            <ItemDescription phoneOnly className="tabular-nums">
              <Version line={line} />
              {phoneSaid && versioned && " · "}
              <MaskedText value={phoneSaid} />
            </ItemDescription>
          )}
        </ItemContent>
        <ItemMeta
          className="max-w-32 truncate tabular-nums max-sm:hidden"
          title={[line.version, line.latest].filter(Boolean).join(" → ")}
        >
          <Version line={line} />
        </ItemMeta>
        <ItemMeta align="start" hideBelow="lg">
          {line.method}
        </ItemMeta>
        <ItemMeta
          align="start"
          hideBelow="md"
          className="max-w-48 truncate"
          title={masked ? undefined : said}
        >
          <MaskedText value={said} />
        </ItemMeta>
        <ItemActions>
          {action && !(action.kind === "signIn" && signIn) && (
            <Button
              size="sm"
              variant={action.kind === "cancel" ? "ghost" : "outline"}
              onClick={() => onAct(action)}
            >
              {actionLabel(action)}
            </Button>
          )}
          <StatusMark
            tone={line.status.tone}
            busy={line.status.busy}
            label={privateText(line.status.label, masked)}
          />
          <AgentMenu
            line={line}
            onSignIn={
              line.signIn && !signIn && action?.kind !== "signIn"
                ? () => onAct({ kind: "signIn" })
                : undefined
            }
            onRefresh={onRefresh}
            onRemove={onRemove}
          />
        </ItemActions>
      </Item>
      {signIn && <SignInPanel state={signIn} onCancel={onSignInCancel} />}
      {open && (
        <AgentDetail
          line={line}
          onConfigure={onConfigure}
          onAnotherPath={onAnotherPath}
          antigravity={antigravity}
        />
      )}
      {error && <PrivateError className="col-span-full ps-8">{error}</PrivateError>}
    </>
  );
}

function AgentMenu({
  line,
  onSignIn,
  onRefresh,
  onRemove,
}: {
  line: AgentLine;
  // onSignIn is there where signing in is not the row's own action.
  onSignIn: (() => void) | undefined;
  onRefresh: () => void;
  onRemove: () => void;
}) {
  const path = line.current?.path;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            className="relative touch-target"
            aria-label={t("agents.menu", { name: line.name })}
          />
        }
      >
        <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sheetTitle={line.name}>
        {onSignIn && (
          <DropdownMenuItem onClick={onSignIn}>
            <HugeiconsIcon icon={Login03Icon} strokeWidth={2} />
            {t("agents.signIn")}
          </DropdownMenuItem>
        )}
        <DropdownMenuItem onClick={onRefresh}>
          <HugeiconsIcon icon={RefreshIcon} strokeWidth={2} />
          {t("agents.check")}
        </DropdownMenuItem>
        {path && (
          <DropdownMenuItem onClick={() => void copyPrivateText(path)}>
            <HugeiconsIcon icon={Copy01Icon} strokeWidth={2} />
            {t("agents.copyPath")}
          </DropdownMenuItem>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onClick={onRemove}>
          {t("agents.remove")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// useNow is the time, each second while shown.
function useNow() {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  return now;
}

const timeLeft = (ms: number) => {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};

const shownUrl = (url: string) => {
  try {
    const u = new URL(url);
    return `${u.host}${u.pathname === "/" ? "" : u.pathname}`;
  } catch {
    return url;
  }
};

// SignInPanel is the vendor's page and one-time code, on the device that
// asked for them alone.
function SignInPanel({
  state,
  onCancel,
}: {
  state: NonNullable<SignInState>;
  onCancel: () => void;
}) {
  const now = useNow();
  const masked = useMasking();
  const c = state.challenge;
  return (
    <div className="col-span-full my-2 flex flex-wrap items-end gap-4 rounded-lg bg-muted p-4">
      <div className="flex min-w-0 flex-col gap-2">
        {state.problem !== undefined ? (
          <PrivateError>{t("agents.signInFailed", { problem: state.problem })}</PrivateError>
        ) : masked ? (
          "***"
        ) : c ? (
          <>
            <span className="flex items-center gap-2 text-muted-foreground text-sm tabular-nums">
              <a
                href={c.url}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex min-w-0 items-center gap-1 text-foreground underline underline-offset-4"
              >
                <span className="truncate">{shownUrl(c.url)}</span>
                <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} className="size-3" />
              </a>
              {c.expiresMs > 0n && (
                <>
                  <span aria-hidden>·</span>
                  {timeLeft(Number(c.expiresMs) - now)}
                </>
              )}
            </span>
            {c.code && (
              // A code with its own separators ("ABCD-1234") as it is.
              <CodeReadout
                value={c.code}
                group={/[^0-9A-Za-z]/.test(c.code) ? 0 : 4}
                label={t("agents.code")}
              />
            )}
          </>
        ) : (
          <StatusMark tone="info" busy label={t("agents.signIn")} />
        )}
      </div>
      <div className="ms-auto flex items-center gap-2">
        {c?.code && state.problem === undefined && (
          <CopyButton
            value={c.code}
            variant="outline"
            showLabel
            labels={{ copy: t("agents.copy") }}
          />
        )}
        <Button size="sm" variant="ghost" onClick={onCancel}>
          {t("dialog.cancel")}
        </Button>
      </div>
    </div>
  );
}

// AgentDetail is what an agent's row opens to: the program it runs,
// where that was found, and turning it off.
function AgentDetail({
  line,
  onConfigure,
  onAnotherPath,
  antigravity,
}: {
  line: AgentLine;
  onConfigure: (change: { enabled?: boolean; installation?: string }) => void;
  onAnotherPath: () => void;
  antigravity: ReactNode;
}) {
  const masked = useMasking();
  const c = line.current;
  const program = line.custom
    ? [line.custom.executable, ...line.custom.args].join(" ")
    : (c?.path ?? "");
  return (
    <div className="col-span-full flex flex-wrap items-center gap-x-2 gap-y-1 ps-8 pb-2 text-muted-foreground text-sm">
      {line.custom ? (
        <span className="min-w-0 truncate px-2 font-mono text-foreground">
          <MaskedText value={program} />
        </span>
      ) : (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="sm"
                className="max-w-full font-mono text-foreground"
                aria-label={t("agents.program")}
              />
            }
          >
            <span className="truncate">
              <MaskedText value={program || t("agents.automatic")} />
            </span>
            <HugeiconsIcon icon={ArrowDown01Icon} strokeWidth={2} />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" sheetTitle={t("agents.program")}>
            <DropdownMenuRadioGroup
              value={line.chosen}
              onValueChange={(installation: string) => onConfigure({ installation })}
            >
              <DropdownMenuRadioItem value="">{t("agents.automatic")}</DropdownMenuRadioItem>
              {line.candidates.map((p) => (
                <DropdownMenuRadioItem key={p.id} value={p.id} className="font-mono">
                  <MaskedText value={p.path} />
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={onAnotherPath}>{t("agents.anotherPath")}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <Facts
        items={[
          ...(c ? [foundName(c.found), c.runtime] : []),
          line.method,
          line.email && <Masked value={line.email} />,
        ].filter(Boolean)}
      />
      {line.note && (
        <p className="order-last basis-full px-2 break-words">{privateText(line.note, masked)}</p>
      )}
      {line.capabilities.length > 0 && (
        <div className="order-last flex basis-full flex-wrap items-center gap-1 px-2 pt-1">
          <span className="sr-only">{t("agents.capabilities")}</span>
          {line.capabilities.map((cap) =>
            cap.supported ? (
              <Badge key={cap.id} variant="secondary">
                {cap.label}
              </Badge>
            ) : (
              <Tooltip key={cap.id}>
                <TooltipTrigger
                  render={
                    <Badge
                      variant="outline"
                      className="text-muted-foreground line-through opacity-60"
                    />
                  }
                >
                  {cap.label}
                </TooltipTrigger>
                <TooltipContent>
                  {t("agents.cap.unsupported", { agent: line.name, capability: cap.label })}
                </TooltipContent>
              </Tooltip>
            ),
          )}
        </div>
      )}
      {antigravity}
      <span className="ms-auto flex items-center gap-2">
        <label htmlFor={`agent-on-${line.id}`}>{t("agents.on")}</label>
        <Switch
          id={`agent-on-${line.id}`}
          checked={line.enabled}
          onCheckedChange={(enabled) => onConfigure({ enabled })}
        />
      </span>
    </div>
  );
}

function AddAgentMenu({
  recipes,
  onRecipe,
  onCustom,
}: {
  recipes: AddableRecipe[];
  onRecipe: (r: AddableRecipe) => void;
  onCustom: (acp: boolean) => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<Item size="compact" render={<button type="button" />} className="col-span-full" />}
      >
        <ItemMedia variant="icon" className="text-muted-foreground">
          <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} />
        </ItemMedia>
        <ItemContent>
          <ItemTitle className="font-normal text-muted-foreground">{t("agents.add")}</ItemTitle>
        </ItemContent>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" sheetTitle={t("agents.add")}>
        {recipes.map((r) => (
          <DropdownMenuItem key={r.id} onClick={() => onRecipe(r)}>
            {agentIcon(r.id)}
            {r.name}
          </DropdownMenuItem>
        ))}
        {recipes.length > 0 && <DropdownMenuSeparator />}
        <DropdownMenuItem onClick={() => onCustom(false)}>
          <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
          {t("agents.addProgram")}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => onCustom(true)}>
          <HugeiconsIcon icon={CommandLineIcon} strokeWidth={2} />
          {t("agents.addAcp")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
