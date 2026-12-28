import type { Remote } from "@openvandra/keywire/state";
import { importGitSkills, type RegistrySkill, type Skill, searchSkillRegistry } from "@vandra/app";
import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import { Switch } from "@/components/ui/switch";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { formatInstalls, isRegistrySkillInstalled, type KnownSkillAgent } from "./skills.ts";

export function SkillRegistryDialog({
  client,
  skills,
  agents,
  onClose,
}: {
  client: Remote;
  skills: readonly Skill[];
  agents: KnownSkillAgent[];
  onClose: () => void;
}) {
  const t = useMessages();
  const [queryText, setQueryText] = useState("");
  const [results, setResults] = useState<RegistrySkill[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [installingId, setInstallingId] = useState("");
  const [installedIds, setInstalledIds] = useState<Record<string, boolean>>({});
  const [selectedAgents, setSelectedAgents] = useState<string[]>([]);
  const [local, setLocal] = useState(false);
  const [error, setError] = useState("");
  const reqSeq = useRef(0);

  const runSearch = useCallback(
    async (q: string) => {
      const seq = ++reqSeq.current;
      setLoading(true);
      setError("");
      try {
        const list = await searchSkillRegistry(client, q.trim(), 25);
        if (seq === reqSeq.current) setResults(list);
      } catch (e) {
        if (seq === reqSeq.current) {
          setError(e instanceof Error ? e.message : t("skills.registryFailed"));
        }
      } finally {
        if (seq === reqSeq.current) setLoading(false);
      }
    },
    [client, t],
  );

  useEffect(() => {
    const delay = queryText.trim() === "" ? 0 : 250;
    const timer = setTimeout(() => {
      void runSearch(queryText);
    }, delay);
    return () => clearTimeout(timer);
  }, [queryText, runSearch]);

  const toggleAgent = (id: string, checked: boolean) => {
    setSelectedAgents((prev) =>
      checked ? [...new Set([...prev, id])] : prev.filter((a) => a !== id),
    );
  };

  const onSearchSubmit = (e: FormEvent) => {
    e.preventDefault();
    void runSearch(queryText);
  };

  const install = async (item: RegistrySkill) => {
    if (!item.installable || installingId) return;
    setInstallingId(item.id);
    setError("");
    try {
      await importGitSkills(client, {
        repo: item.source,
        skillNames: [item.skillId || item.name],
        agents: [...selectedAgents].sort(),
        local,
        enabled: true,
      });
      setInstalledIds((prev) => ({ ...prev, [item.id]: true }));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.importGitFailed"));
    } finally {
      setInstallingId("");
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("skills.registryTitle")}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <form onSubmit={onSearchSubmit} className="flex items-center gap-2">
            <Input
              aria-label={t("skills.registrySearchPlaceholder")}
              placeholder={t("skills.registrySearchPlaceholder")}
              value={queryText}
              onChange={(e) => {
                setQueryText(e.target.value);
                setError("");
              }}
            />
            <Button type="submit" size="sm" disabled={loading}>
              {loading ? t("skills.registrySearching") : t("skills.registrySearch")}
            </Button>
          </form>
          <FieldGroup>
            {agents.length > 0 && (
              <Field>
                <FieldLabel>{t("skills.agents")}</FieldLabel>
                <FieldDescription>{t("skills.agentsHint")}</FieldDescription>
                <div className="flex flex-wrap gap-3 pt-1">
                  {agents.map((a) => {
                    const checked = selectedAgents.includes(a.id);
                    const id = `skill-reg-agent-${a.id}`;
                    return (
                      <label key={a.id} htmlFor={id} className="flex items-center gap-2 text-sm">
                        <Checkbox
                          id={id}
                          checked={checked}
                          onCheckedChange={(v) => toggleAgent(a.id, v === true)}
                        />
                        <span>{a.name}</span>
                      </label>
                    );
                  })}
                </div>
              </Field>
            )}
            <Field orientation="responsive">
              <FieldLabel htmlFor="skill-reg-local">{t("skills.localOnly")}</FieldLabel>
              <div className="flex">
                <Switch id="skill-reg-local" checked={local} onCheckedChange={setLocal} />
              </div>
            </Field>
          </FieldGroup>
          {error && <PrivateError>{error}</PrivateError>}
          {results && (
            <ItemGroup>
              {results.length === 0 && <EmptyNote label={t("skills.registryEmpty")} />}
              {results.map((item) => {
                const alreadyInstalled =
                  Boolean(installedIds[item.id]) || isRegistrySkillInstalled(skills, item);
                const installs = formatInstalls(item.installs);
                return (
                  <Item key={item.id} size="compact" role="listitem">
                    <ItemContent className="min-w-0">
                      <ItemTitle>
                        <span className="truncate">{item.name}</span>
                        {item.official && (
                          <Badge variant="secondary">{t("skills.registryOfficial")}</Badge>
                        )}
                        {alreadyInstalled && (
                          <Badge variant="outline">{t("skills.registryInstalled")}</Badge>
                        )}
                      </ItemTitle>
                      <ItemDescription className="truncate">
                        {item.source}
                        {installs && ` · ${t("skills.registryInstalls", { count: installs })}`}
                      </ItemDescription>
                    </ItemContent>
                    <ItemActions>
                      {item.installable ? (
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={alreadyInstalled || installingId !== ""}
                          onClick={() => void install(item)}
                        >
                          {installingId === item.id
                            ? t("skills.importing")
                            : alreadyInstalled
                              ? t("skills.registryInstalled")
                              : t("skills.registryInstall")}
                        </Button>
                      ) : (
                        <a
                          href={item.url}
                          target="_blank"
                          rel="noreferrer"
                          className="text-muted-foreground text-xs underline"
                        >
                          {t("skills.registryOpen")}
                        </a>
                      )}
                    </ItemActions>
                  </Item>
                );
              })}
            </ItemGroup>
          )}
          <div className="flex justify-end">
            <Button type="button" variant="ghost" size="sm" onClick={onClose}>
              {t("skills.close")}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
