import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { workspaceKeys } from "../workspace/queries";

export function templateListOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.templates(wsId),
    queryFn: () => api.listTemplates(),
    enabled: !!wsId,
  });
}

export function templateDetailOptions(wsId: string, templateId: string) {
  return queryOptions({
    queryKey: workspaceKeys.template(wsId, templateId),
    queryFn: () => api.getTemplate(templateId),
    enabled: !!wsId && !!templateId,
  });
}

/**
 * Refreshes the template list and every cached template detail of the
 * workspace. Returns a promise that settles once the refetches finish.
 */
export function invalidateTemplates(queryClient: QueryClient, wsId: string) {
  return queryClient.invalidateQueries({ queryKey: workspaceKeys.templates(wsId) });
}

/**
 * Refreshes the agents, squads and skills of the workspace after a template is
 * applied, so the lists the user returns to show what was created.
 */
export async function invalidateTemplateTargets(
  queryClient: QueryClient,
  wsId: string,
) {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) }),
    queryClient.invalidateQueries({ queryKey: workspaceKeys.squads(wsId) }),
    queryClient.invalidateQueries({ queryKey: workspaceKeys.skills(wsId) }),
  ]);
}
