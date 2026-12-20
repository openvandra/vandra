import type { NodeIdentity } from "@vandra/app";
import type { ComponentProps } from "react";
import { useMemo } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import type { NodeClient } from "../node/nodes.ts";
import { networkChoices } from "./childDefaults.ts";
import { NewConversation } from "./NewConversation.tsx";
import type { NodeModel } from "./nodeModels.ts";
import { ProjectChildDefaults } from "./ProjectChildDefaults.tsx";
import { ProjectPage } from "./ProjectPage.tsx";
import type { Project } from "./projects.ts";
import { pastIn, unlistedOf, withArchived } from "./projects.ts";
import { projectUsage } from "./projectsList.ts";
import { useBranches } from "./useBranches.ts";

// ProjectView is a project's page with the composer that starts a
// conversation in it, the machine and project already chosen.
export function ProjectView({
  project,
  node,
  model,
  models,
  machine,
  onCommand,
  href,
  draft,
}: {
  project: Project;
  node: NodeClient;
  model: NodeModel;
  models: Map<string, NodeModel>;
  machine: NodeIdentity | undefined;
  onCommand: ComponentProps<typeof ProjectPage>["onCommand"];
  href: (session: string) => string;
  // draft is what a new conversation needs but its project.
  draft: Omit<ComponentProps<typeof NewConversation>, "project" | "chosen" | "header" | "children">;
}) {
  const spent = useMemo(
    () => projectUsage(model.hours).get(project.path),
    [model.hours, project.path],
  );
  const branch = useBranches(node.entry.state === "connected" ? node.client : undefined, [
    project.path,
  ])?.get(project.path);
  const { agents, providers } = networkChoices(models.values());
  return (
    <NewConversation
      {...draft}
      project={project.path}
      chosen="project"
      header={<AgentAppHeader project={project} />}
    >
      <ProjectPage
        synced={model.synced}
        {...(draft.node ? { node: draft.node } : {})}
        project={project}
        sessions={model.sessions}
        requests={model.requests}
        usage={model.usage}
        spent={spent}
        branch={branch}
        startDefaults={
          // The project's Node resolves them, by the Network's setting as
          // it holds it.
          <ProjectChildDefaults
            client={node.client}
            path={project.path}
            held={model.projectDefaults.get(project.path)}
            network={model.childDefaults}
            agents={agents}
            providers={providers}
          />
        }
        machine={machine}
        href={href}
        onCommand={onCommand}
        past={pastIn(
          withArchived(model.history, model.sessions),
          project.path,
          unlistedOf(model.sessions),
        )}
        agents={model.agents}
        commands={model.commands}
        client={node.client}
      />
    </NewConversation>
  );
}
