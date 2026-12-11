import type { Remote } from "@bowl42/keywire/state";
import { ArrowRight01Icon, PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { createToken, decodeToken, revokeToken, TOKENS, type Token, TokenLevel } from "@vandra/app";
import { useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { CopyButton } from "@/components/copy-button";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { noRows, useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { getMessageLocale, type MessageKey } from "../shared/messages.ts";
import { useMessages } from "../shared/useMessages.ts";
import { type ScopeKind, scopeKinds, scopeOf, tokenExpiry, tokenScope } from "./accessTokens.ts";
import { relative } from "./PastSessions.tsx";

const levels = [TokenLevel.READ, TokenLevel.MESSAGE, TokenLevel.CONTROL] as const;
const levelKeys: Record<number, MessageKey> = {
  [TokenLevel.READ]: "tokens.level.read",
  [TokenLevel.MESSAGE]: "tokens.level.message",
  [TokenLevel.CONTROL]: "tokens.level.control",
  [TokenLevel.MANAGE]: "tokens.level.manage",
};
const scopeKeys: Record<ScopeKind, MessageKey> = {
  network: "tokens.scope.network",
  node: "tokens.scope.node",
  project: "tokens.scope.project",
  session: "tokens.scope.session",
};

// AccessTokens lists each machine's personal access tokens, and makes and
// revokes them: a token belongs to the machine it was made on.
export function AccessTokens({ nodes }: { nodes: NodeClient[] }) {
  return (
    <>
      {nodes.map((n) => (
        <NodeTokens key={n.entry.key} name={n.entry.name} client={n.client} />
      ))}
    </>
  );
}

function NodeTokens({ name, client }: { name: string; client: Remote }) {
  const t = useMessages();
  const rows = useCollection(client, TOKENS);
  const tokens = (rows ?? noRows)
    .map((r) => decodeToken(r.data))
    .sort((a, b) => Number(b.createdMs - a.createdMs));
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const revoke = (id: string) => {
    setBusy(true);
    setError("");
    void revokeToken(client, id)
      .catch(() => setError(t("tokens.revokeFailed")))
      .finally(() => setBusy(false));
  };
  return (
    <AgentAppProjectSection title={name}>
      <ItemGroup>
        {rows !== undefined && !tokens.length && <EmptyNote label={t("tokens.empty")} />}
        {tokens.map((k) => (
          <TokenRow key={k.id} token={k} busy={busy} onRevoke={() => revoke(k.id)} />
        ))}
        <NewToken client={client} />
      </ItemGroup>
      {error && <FieldError>{error}</FieldError>}
    </AgentAppProjectSection>
  );
}

function TokenRow({
  token,
  busy,
  onRevoke,
}: {
  token: Token;
  busy: boolean;
  onRevoke: () => void;
}) {
  const t = useMessages();
  const { kind, target } = scopeOf(token.scope);
  const date = new Intl.DateTimeFormat(getMessageLocale(), { dateStyle: "medium" });
  return (
    <Item size="compact" role="listitem">
      <ItemContent className="min-w-0">
        <ItemTitle>
          <span className="truncate">{token.name}</span>
          <Badge variant="outline">{t(levelKeys[token.level] ?? "tokens.level.read")}</Badge>
        </ItemTitle>
        <ItemDescription className="truncate">
          {t(scopeKeys[kind])}
          {target && ` · ${target}`} ·{" "}
          {t("tokens.expires", { date: date.format(new Date(Number(token.expiresMs))) })} ·{" "}
          {token.lastUsedMs > 0n
            ? t("tokens.used", { when: relative(Number(token.lastUsedMs)) })
            : t("tokens.unused")}
        </ItemDescription>
      </ItemContent>
      <ItemActions>
        <Button variant="ghost" size="sm" disabled={busy} onClick={onRevoke}>
          {t("tokens.revoke")}
        </Button>
      </ItemActions>
    </Item>
  );
}

// NewToken makes a token; its secret is shown once, here, and kept nowhere.
function NewToken({ client }: { client: Remote }) {
  const t = useMessages();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [level, setLevel] = useState<TokenLevel>(TokenLevel.READ);
  const [kind, setKind] = useState<ScopeKind>("node");
  const [target, setTarget] = useState("");
  const [days, setDays] = useState("30");
  const [secret, setSecret] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const scope = tokenScope(kind, target);
  const levelItems = levels.map((l) => ({ value: String(l), label: t(levelKeys[l]!) }));
  const scopeItems = scopeKinds.map((k) => ({ value: k, label: t(scopeKeys[k]) }));
  const make = async () => {
    const expiresMs = tokenExpiry(days);
    if (!scope || expiresMs === null || !name.trim()) return;
    setBusy(true);
    setError("");
    try {
      const { token } = await createToken(client, { name: name.trim(), scope, level, expiresMs });
      setSecret(token);
    } catch {
      setError(t("tokens.createFailed"));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) {
          setName("");
          setTarget("");
          setDays("30");
          setSecret("");
          setError("");
        }
      }}
    >
      <DialogTrigger render={<Item size="compact" render={<button type="button" />} />}>
        <ItemMedia variant="icon" className="text-muted-foreground">
          <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} />
        </ItemMedia>
        <ItemContent>
          <ItemTitle>{t("tokens.create")}</ItemTitle>
        </ItemContent>
        <ItemMedia variant="icon" className="text-muted-foreground">
          <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} />
        </ItemMedia>
      </DialogTrigger>
      <DialogContent closeLabel={t("markdown.close")}>
        <DialogHeader>
          <DialogTitle>{t("tokens.create")}</DialogTitle>
        </DialogHeader>
        {secret ? (
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="token-secret">{t("tokens.secret")}</FieldLabel>
              <Input id="token-secret" value={secret} readOnly />
              <CopyButton value={secret} />
              <FieldDescription>{t("tokens.shownOnce")}</FieldDescription>
            </Field>
          </FieldGroup>
        ) : (
          <FieldGroup>
            <Field orientation="responsive">
              <FieldLabel htmlFor="token-name">{t("tokens.name")}</FieldLabel>
              <Input
                id="token-name"
                value={name}
                maxLength={100}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field orientation="responsive">
              <FieldLabel htmlFor="token-level">{t("tokens.level")}</FieldLabel>
              <Select
                items={levelItems}
                value={String(level)}
                onValueChange={(v) => typeof v === "string" && setLevel(Number(v) as TokenLevel)}
              >
                <SelectTrigger id="token-level" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {levelItems.map((i) => (
                    <SelectItem key={i.value} value={i.value}>
                      {i.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
            <Field orientation="responsive">
              <FieldLabel htmlFor="token-scope">{t("tokens.scope")}</FieldLabel>
              <Select
                items={scopeItems}
                value={kind}
                onValueChange={(v) => typeof v === "string" && setKind(v as ScopeKind)}
              >
                <SelectTrigger id="token-scope" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {scopeItems.map((i) => (
                    <SelectItem key={i.value} value={i.value}>
                      {i.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
            {(kind === "project" || kind === "session") && (
              <Field orientation="responsive">
                <FieldLabel htmlFor="token-target">
                  {t(kind === "project" ? "tokens.directory" : "tokens.sessionId")}
                </FieldLabel>
                <Input
                  id="token-target"
                  value={target}
                  onChange={(e) => setTarget(e.target.value)}
                />
              </Field>
            )}
            <Field orientation="responsive">
              <FieldLabel htmlFor="token-days">{t("tokens.days")}</FieldLabel>
              <Input
                id="token-days"
                type="number"
                min="1"
                max="365"
                value={days}
                onChange={(e) => setDays(e.target.value)}
              />
            </Field>
            <Field>
              <Button
                disabled={busy || !name.trim() || !scope || tokenExpiry(days) === null}
                onClick={() => void make()}
              >
                {t("tokens.create")}
              </Button>
            </Field>
            {error && <FieldError>{error}</FieldError>}
          </FieldGroup>
        )}
      </DialogContent>
    </Dialog>
  );
}
