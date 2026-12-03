import type { Remote } from "@bowl42/keywire/state";
import { LinkSquare02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type Invite, openInvite } from "@vandra/app";
import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { CopyButton, type CopyButtonLabels } from "@/components/copy-button";
import { ToolCallData } from "@/components/tool-call-data";
import { Button } from "@/components/ui/button";
import { FieldError } from "@/components/ui/field";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { t } from "../shared/messages.ts";
import { downloads, installCommand, joinLink } from "./addMachine.ts";
import { SetupStep, SetupSteps } from "./SetupSteps.tsx";
import { clock } from "./turns.ts";
import { useExpiry } from "./useExpiry.ts";

type System = "mac" | "windows" | "linux";

// AddMachinePage walks through adding another machine to the Network:
// installing Vandra there and joining by an invite of this Node's.
export function AddMachinePage({ client }: { client: Remote }) {
  const [system, setSystem] = useState<System>("mac");
  const [invite, setInvite] = useState<Invite>();
  const [error, setError] = useState("");
  const request = useRef(0);
  const renew = useCallback(async () => {
    const current = ++request.current;
    setInvite(undefined);
    setError("");
    try {
      const next = await openInvite(client);
      if (current === request.current) setInvite(next);
    } catch (e) {
      if (current === request.current)
        setError(t("add.failed", { error: e instanceof Error ? e.message : String(e) }));
    }
  }, [client]);
  useEffect(() => {
    void renew();
    return () => {
      request.current++;
    };
  }, [renew]);
  useExpiry(invite?.expiresMs);
  const expired = invite !== undefined && Number(invite.expiresMs) <= Date.now();
  const link = invite && !expired ? joinLink(invite.links) : undefined;
  const validity = error ? (
    <FieldError>{error}</FieldError>
  ) : invite ? (
    <p className="flex flex-wrap items-center gap-2 text-muted-foreground text-sm">
      {expired ? t("add.expired") : t("add.until", { time: clock(Number(invite.expiresMs)) })}
      <Button variant="outline" size="sm" onClick={() => void renew()}>
        {t("add.newInvite")}
      </Button>
    </p>
  ) : null;
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={t("nodes.add")}>
        <Tabs value={system} onValueChange={(v) => setSystem(v as System)}>
          <TabsList>
            <TabsTrigger value="mac">Mac</TabsTrigger>
            <TabsTrigger value="windows">Windows</TabsTrigger>
            <TabsTrigger value="linux">Linux</TabsTrigger>
          </TabsList>
          <TabsContent value="mac" className="pt-4">
            <AppSteps link={link} validity={validity}>
              <OutLink href={downloads.mac}>{t("add.downloadMac")}</OutLink>
            </AppSteps>
          </TabsContent>
          <TabsContent value="windows" className="pt-4">
            <AppSteps link={link} validity={validity}>
              <div className="flex flex-wrap gap-2">
                <OutLink href={downloads.windowsAmd64}>x64</OutLink>
                <OutLink href={downloads.windowsArm64}>ARM64</OutLink>
              </div>
            </AppSteps>
          </TabsContent>
          <TabsContent value="linux" className="pt-4">
            <SetupSteps>
              <SetupStep n={1} title={t("add.run")}>
                {link ? (
                  <ToolCallData
                    value={installCommand(link)}
                    language="shellscript"
                    title={t("add.terminal")}
                    note={t("add.runNote")}
                    labels={{
                      copy: t("code.copy"),
                      copied: t("turn.copied"),
                      failed: t("copy.failed"),
                    }}
                  />
                ) : (
                  invite &&
                  !expired && <p className="text-muted-foreground text-sm">{t("add.noLink")}</p>
                )}
                {validity}
              </SetupStep>
              <SetupStep n={2} title={t("add.approvePrinted")} />
            </SetupSteps>
          </TabsContent>
        </Tabs>
      </AgentAppPage>
    </>
  );
}

// AppSteps are the app's way in, on a Mac or Windows: download it, open it
// and join, from nearby or by the invite link.
function AppSteps({
  link,
  validity,
  children,
}: {
  link: string | undefined;
  validity: ReactNode;
  children: ReactNode;
}) {
  return (
    <SetupSteps>
      <SetupStep n={1} title={t("add.download")}>
        {children}
      </SetupStep>
      <SetupStep n={2} title={t("add.open")}>
        <p className="text-muted-foreground text-sm">{t("add.nearby")}</p>
        {link && (
          <InputGroup>
            <InputGroupInput
              readOnly
              value={link}
              className="font-mono"
              aria-label={t("first.link")}
            />
            <InputGroupAddon align="inline-end">
              <CopyButton
                value={link}
                labels={
                  {
                    copy: t("add.copyLink"),
                    copied: t("turn.copied"),
                    failed: t("copy.failed"),
                  } satisfies CopyButtonLabels
                }
              />
            </InputGroupAddon>
          </InputGroup>
        )}
        {validity}
      </SetupStep>
      <SetupStep n={3} title={t("add.approve")} />
    </SetupSteps>
  );
}

function OutLink({ href, children }: { href: string; children: ReactNode }) {
  return (
    <Button
      variant="outline"
      size="sm"
      className="justify-self-start"
      render={<a href={href} target="_blank" rel="noopener noreferrer" />}
    >
      {children}
      <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} data-icon="inline-end" />
    </Button>
  );
}
