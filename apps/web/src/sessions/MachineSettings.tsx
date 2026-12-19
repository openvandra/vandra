import type { Remote } from "@bowl42/keywire/state";
import {
  ArrowDown01Icon,
  Download04Icon,
  Key01Icon,
  Link01Icon,
  PlayIcon,
  RefreshIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  checkUpdate,
  decodeStartSettings,
  decodeUpdate,
  START_SETTINGS,
  START_SETTINGS_ID,
  type StartSettings,
  setStartSettings,
  setUpdateAutoCheck,
  UPDATE,
  UpdateState,
} from "@vandra/app";
import { type ComponentProps, type ReactNode, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemGroupLabel,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { formatNumber } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { updateError } from "./update.ts";

// MachineSettings are the machine's own: how it looks for releases, how
// it starts the sessions agents ask for, and its key and addresses.
export function MachineSettings({ node }: { node: NodeClient }) {
  const online = node.entry.state === "connected";
  return (
    <ItemGroup>
      <ItemGroupLabel render={(props) => <h2 {...props} />}>{t("machine.title")}</ItemGroupLabel>
      {online && <UpdateRow client={node.client} />}
      {online && <StartRows client={node.client} />}
      <Item size="compact">
        <ItemMedia variant="icon" className="text-muted-foreground">
          <HugeiconsIcon icon={Key01Icon} strokeWidth={2} />
        </ItemMedia>
        <ItemContent>
          <ItemTitle className="font-mono font-normal text-muted-foreground" title={node.entry.key}>
            {node.entry.key}
          </ItemTitle>
        </ItemContent>
      </Item>
      <Endpoints endpoints={node.entry.endpoints} />
    </ItemGroup>
  );
}

// Choice is a setting's value, chosen from a menu under it.
function Choice({
  icon,
  label,
  value,
  options,
  onChange,
  children,
}: {
  icon: ComponentProps<typeof HugeiconsIcon>["icon"];
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
  children?: ReactNode;
}) {
  return (
    <Item size="compact">
      <ItemMedia variant="icon" className="text-muted-foreground">
        <HugeiconsIcon icon={icon} strokeWidth={2} />
      </ItemMedia>
      <ItemContent>
        <ItemTitle>{label}</ItemTitle>
      </ItemContent>
      <ItemActions>
        {children}
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="sm"
                className="text-muted-foreground"
                aria-label={label}
              />
            }
          >
            {options.find((o) => o.value === value)?.label}
            <HugeiconsIcon icon={ArrowDown01Icon} strokeWidth={2} data-icon="inline-end" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" sheetTitle={label}>
            <DropdownMenuRadioGroup value={value} onValueChange={(v: string) => onChange(v)}>
              {options.map((o) => (
                <DropdownMenuRadioItem key={o.value} value={o.value}>
                  {o.label}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </ItemActions>
    </Item>
  );
}

function UpdateRow({ client }: { client: Remote }) {
  const rows = useCollection(client, UPDATE);
  const row = rows?.find((r) => r.id === UPDATE);
  const update = row && decodeUpdate(row.data);
  const [error, setError] = useState("");
  // A Node that tells no update manages none.
  if (!update) return null;
  const act = async (query: () => Promise<unknown>) => {
    setError("");
    try {
      await query();
    } catch (e) {
      setError(updateError(e));
    }
  };
  const working = update.state === UpdateState.CHECKING || update.state === UpdateState.DOWNLOADING;
  return (
    <>
      <Choice
        icon={Download04Icon}
        label={t("machine.updates")}
        value={update.autoCheck ? "auto" : "manual"}
        options={[
          { value: "auto", label: t("machine.updatesAuto") },
          { value: "manual", label: t("machine.updatesManual") },
        ]}
        onChange={(v) => void act(() => setUpdateAutoCheck(client, v === "auto"))}
      >
        <Button
          variant="ghost"
          size="icon-sm"
          className="relative touch-target text-muted-foreground"
          aria-label={t("machine.check")}
          disabled={working}
          onClick={() => void act(() => checkUpdate(client))}
        >
          <HugeiconsIcon icon={RefreshIcon} strokeWidth={2} />
        </Button>
      </Choice>
      {error && <FieldError>{error}</FieldError>}
    </>
  );
}

function StartRows({ client }: { client: Remote }) {
  const rows = useCollection(client, START_SETTINGS);
  const row = rows?.find((r) => r.id === START_SETTINGS_ID);
  const settings = row ? decodeStartSettings(row.data) : undefined;
  const [error, setError] = useState("");
  if (rows === undefined) return null;
  const save = async (next: Pick<StartSettings, "auto" | "choices">) => {
    setError("");
    const out = await setStartSettings(client, next);
    if (!out.accepted) setError(t("command.rejected", { message: out.message }));
  };
  const auto = settings?.auto ?? false;
  const choices = settings?.choices ?? [];
  return (
    <>
      <Choice
        icon={PlayIcon}
        label={t("machine.agentStarts")}
        value={auto ? "auto" : "ask"}
        options={[
          { value: "ask", label: t("machine.askFirst") },
          { value: "auto", label: t("machine.noAsking") },
        ]}
        onChange={(v) => void save({ auto: v === "auto", choices })}
      />
      {choices.map((c) => (
        <Item key={c.agent} size="compact">
          <ItemMedia variant="icon" className="text-muted-foreground">
            {agentIcon(c.agent)}
          </ItemMedia>
          <ItemContent>
            <ItemTitle className="font-normal">{c.agent}</ItemTitle>
            <ItemDescription className="truncate">
              {[c.model || t("startSettings.own"), c.effort, c.permission]
                .filter(Boolean)
                .join(" · ")}
            </ItemDescription>
          </ItemContent>
          <ItemActions>
            <Button
              size="sm"
              variant="ghost"
              className="text-muted-foreground"
              onClick={() =>
                void save({ auto, choices: choices.filter((x) => x.agent !== c.agent) })
              }
            >
              {t("startSettings.forget")}
            </Button>
          </ItemActions>
        </Item>
      ))}
      {error && <FieldError>{error}</FieldError>}
    </>
  );
}

// Endpoints are where the machine listens: the first, and the rest one
// per line when asked for.
function Endpoints({ endpoints }: { endpoints: string[] }) {
  const [open, setOpen] = useState(false);
  const [first, ...rest] = endpoints;
  if (!first) return null;
  return (
    <Item size="compact">
      <ItemMedia variant="icon" className="text-muted-foreground">
        <HugeiconsIcon icon={Link01Icon} strokeWidth={2} />
      </ItemMedia>
      <ItemContent>
        <ItemTitle className="font-mono font-normal text-muted-foreground" title={first}>
          {first}
        </ItemTitle>
        {open &&
          rest.map((e) => (
            <ItemDescription key={e} className="truncate font-mono" title={e}>
              {e}
            </ItemDescription>
          ))}
      </ItemContent>
      {rest.length > 0 && (
        <ItemActions className="self-start">
          <Button
            size="sm"
            variant="ghost"
            className="text-muted-foreground"
            aria-expanded={open}
            onClick={() => setOpen(!open)}
          >
            {open ? t("machine.fewer") : t("machine.all", { n: formatNumber(endpoints.length) })}
          </Button>
        </ItemActions>
      )}
    </Item>
  );
}
