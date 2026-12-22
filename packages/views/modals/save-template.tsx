"use client";

import { useMemo, useState, type ChangeEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, ChevronDown, Info, Loader2, Search, X } from "@multica/ui/icons";
import { toast } from "sonner";
import { api, clientErrorMessage } from "@multica/core/api";
import {
  AGENT_DESCRIPTION_MAX_LENGTH,
  agentDescriptionLength,
  isAgentDescriptionWithinLimit,
} from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { invalidateTemplates, type TemplateKind } from "@multica/core/templates";
import { agentListOptions, squadListOptions } from "@multica/core/workspace/queries";
import type { Agent } from "@multica/core/types";
import {
  Dialog,
  DialogContent,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { CharCounter } from "../agents/components/char-counter";
import {
  PickerItem,
  PickerSection,
} from "../issues/components/pickers/property-picker";
import { useNavigation } from "../navigation";
import { noticeText } from "../templates/template-messages";
import { useT } from "../i18n";

interface SaveSource {
  kind: TemplateKind;
  id: string;
  name: string;
}

function sourceFromData(data?: Record<string, unknown> | null): SaveSource | null {
  const kind = data?.kind;
  if ((kind !== "agent" && kind !== "squad") || typeof data?.sourceId !== "string") {
    return null;
  }
  return {
    kind,
    id: data.sourceId,
    name: typeof data.sourceName === "string" ? data.sourceName : "",
  };
}

/** Counts the skills the viewer cannot open among the agents that enter the template. */
function countRestrictedSkills(
  agentIds: ReadonlySet<string>,
  agents: readonly Pick<Agent, "id" | "skills">[],
): number {
  const restricted = new Set<string>();
  for (const agent of agents) {
    if (!agentIds.has(agent.id)) continue;
    for (const skill of agent.skills ?? []) {
      if (skill.restricted) restricted.add(skill.id);
    }
  }
  return restricted.size;
}

export function SaveTemplateModal({
  open = true,
  onClose,
  onOpenChangeComplete,
  data,
}: {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
}) {
  const { t } = useT("templates");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const queryClient = useQueryClient();

  const initialSource = sourceFromData(data);
  const [source, setSource] = useState<SaveSource | null>(initialSource);
  const [name, setName] = useState(initialSource?.name ?? "");
  const [description, setDescription] = useState("");
  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerSearch, setPickerSearch] = useState("");
  const [error, setError] = useState("");

  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: squads = [] } = useQuery({
    ...squadListOptions(wsId),
    enabled: open && initialSource === null,
  });

  const sourceId = source?.id ?? "";
  const isSquadSource = source?.kind === "squad";
  const previewQuery = useQuery({
    queryKey: ["squads", wsId, sourceId, "export-preview"],
    queryFn: () => api.getSquadExportPreview(sourceId),
    enabled: open && isSquadSource && sourceId !== "",
    refetchOnWindowFocus: false,
  });
  const previewFailed = isSquadSource && previewQuery.isError;

  const excludedMemberCount = isSquadSource
    ? (previewQuery.data?.members.filter(
        (member) => member.member_type === "agent" && !member.accessible,
      ).length ?? 0)
    : 0;
  const restrictedSkillCount = useMemo(() => {
    const agentIds = new Set<string>();
    if (isSquadSource) {
      for (const member of previewQuery.data?.members ?? []) {
        if (member.member_type === "agent" && member.accessible) agentIds.add(member.member_id);
      }
    } else if (sourceId !== "") {
      agentIds.add(sourceId);
    }
    return countRestrictedSkills(agentIds, agents);
  }, [agents, isSquadSource, previewQuery.data, sourceId]);

  const query = pickerSearch.trim().toLowerCase();
  const activeAgents = agents.filter((agent) => !agent.archived_at);
  const agentOptions = activeAgents.filter((agent) => agent.name.toLowerCase().includes(query));
  const squadOptions = squads.filter((squad) => squad.name.toLowerCase().includes(query));

  const save = useMutation({
    mutationFn: (target: SaveSource) =>
      api.saveTemplate({
        kind: target.kind,
        source_id: target.id,
        name: name.trim(),
        ...(description.trim() ? { description: description.trim() } : {}),
      }),
    onSuccess: async (result) => {
      await invalidateTemplates(queryClient, wsId);
      toast.success(t(($) => $.save_dialog.saved_toast, { name: result.template.name }));
      for (const notice of result.notices) {
        toast.info(noticeText(notice, t));
      }
      onClose();
      const params = new URLSearchParams({
        tab: "templates",
        select: result.template.id,
      });
      navigation.push(`${paths.settings()}?${params.toString()}`);
    },
    onError: (err) => {
      setError(clientErrorMessage(err) ?? t(($) => $.save_dialog.save_failed_toast));
    },
  });

  const saving = save.isPending;
  const canSave =
    source !== null &&
    name.trim() !== "" &&
    isAgentDescriptionWithinLimit(description) &&
    !previewFailed &&
    !saving;

  const pickSource = (next: SaveSource) => {
    setSource(next);
    setName(next.name);
    setError("");
    setPickerOpen(false);
    setPickerSearch("");
  };

  const sourceLabel =
    source?.kind === "squad"
      ? t(($) => $.page.source_squad, { name: source.name })
      : source
        ? t(($) => $.page.source_agent, { name: source.name })
        : "";

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !saving) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        showCloseButton={false}
        className="flex !h-auto !max-h-[85%] !w-full !max-w-[460px] flex-col gap-0 overflow-hidden p-0"
      >
        <div className="flex shrink-0 items-start justify-between gap-3 border-b px-5 pt-4 pb-3">
          <DialogTitle className="truncate text-title-sm font-medium">
            {t(($) => $.save_dialog.title)}
          </DialogTitle>
          <button
            type="button"
            disabled={saving}
            onClick={onClose}
            aria-label={t(($) => $.save_dialog.cancel)}
            className="rounded-sm p-1 text-faint-foreground transition-colors hover:bg-accent/60 hover:text-muted-foreground"
          >
            <X className="size-3.5" />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
          {source ? (
            <>
              <p className="text-caption text-muted-foreground">
                {`${t(($) => $.save_dialog.source_label)}: ${sourceLabel}`}
              </p>
              <div className="space-y-1.5">
                <Label htmlFor="save-template-name" className="text-caption text-muted-foreground">
                  {t(($) => $.save_dialog.name_label)}
                </Label>
                <Input
                  id="save-template-name"
                  autoFocus
                  value={name}
                  disabled={saving}
                  onChange={(event: ChangeEvent<HTMLInputElement>) => setName(event.target.value)}
                  className="mt-1"
                />
              </div>
              <div className="space-y-1.5">
                <Label
                  htmlFor="save-template-description"
                  className="text-caption text-muted-foreground"
                >
                  {t(($) => $.save_dialog.description_label)}
                </Label>
                <Textarea
                  id="save-template-description"
                  rows={3}
                  value={description}
                  disabled={saving}
                  maxLength={AGENT_DESCRIPTION_MAX_LENGTH}
                  onChange={(event: ChangeEvent<HTMLTextAreaElement>) =>
                    setDescription(event.target.value)
                  }
                  className="mt-1 field-sizing-fixed resize-y"
                />
                <CharCounter
                  length={agentDescriptionLength(description)}
                  max={AGENT_DESCRIPTION_MAX_LENGTH}
                />
              </div>
              <div className="space-y-1.5 rounded-md border border-border bg-muted/40 px-3 py-2 text-caption text-muted-foreground">
                <p className="flex items-start gap-2">
                  <Info className="mt-0.5 size-3.5 shrink-0" />
                  <span>{t(($) => $.save_dialog.notice_excluded)}</span>
                </p>
                {excludedMemberCount > 0 ? (
                  <p>
                    {t(($) => $.save_dialog.notice_members_excluded, {
                      count: excludedMemberCount,
                    })}
                  </p>
                ) : null}
                {restrictedSkillCount > 0 ? (
                  <p>
                    {t(($) => $.save_dialog.notice_skills_excluded, {
                      count: restrictedSkillCount,
                    })}
                  </p>
                ) : null}
              </div>
            </>
          ) : (
            <div className="space-y-1.5">
              <Label className="text-caption text-muted-foreground">
                {t(($) => $.save_dialog.source_label)}
              </Label>
              <Popover
                open={pickerOpen}
                onOpenChange={(next) => {
                  setPickerOpen(next);
                  if (!next) setPickerSearch("");
                }}
              >
                <PopoverTrigger
                  disabled={saving || (activeAgents.length === 0 && squads.length === 0)}
                  className="mt-1 flex w-full min-w-0 items-center gap-3 rounded-lg border border-border bg-background px-3 py-2.5 text-left text-body transition-colors hover:bg-muted disabled:pointer-events-none disabled:opacity-50"
                >
                  <span className="min-w-0 flex-1 truncate text-muted-foreground">
                    {t(($) => $.save_dialog.source_picker_placeholder)}
                  </span>
                  <ChevronDown className="size-4 shrink-0 text-muted-foreground" />
                </PopoverTrigger>
                <PopoverContent align="start" className="w-[var(--anchor-width)] p-0">
                  <div className="border-b px-2 py-1.5">
                    <div className="relative">
                      <Search className="pointer-events-none absolute left-1 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                      <input
                        autoFocus
                        type="text"
                        aria-label={t(($) => $.save_dialog.source_picker_search)}
                        value={pickerSearch}
                        onChange={(event: ChangeEvent<HTMLInputElement>) =>
                          setPickerSearch(event.target.value)
                        }
                        placeholder={t(($) => $.save_dialog.source_picker_search)}
                        className="w-full bg-transparent pl-5 text-body outline-none placeholder:text-muted-foreground"
                      />
                    </div>
                  </div>
                  <div className="max-h-72 overflow-y-auto p-1">
                    {agentOptions.length > 0 ? (
                      <PickerSection label={t(($) => $.save_dialog.source_group_agents)}>
                        {agentOptions.map((agent) => (
                          <PickerItem
                            key={agent.id}
                            selected={false}
                            onClick={() =>
                              pickSource({ kind: "agent", id: agent.id, name: agent.name })
                            }
                          >
                            <span className="truncate">{agent.name}</span>
                          </PickerItem>
                        ))}
                      </PickerSection>
                    ) : null}
                    {squadOptions.length > 0 ? (
                      <PickerSection label={t(($) => $.save_dialog.source_group_squads)}>
                        {squadOptions.map((squad) => (
                          <PickerItem
                            key={squad.id}
                            selected={false}
                            onClick={() =>
                              pickSource({ kind: "squad", id: squad.id, name: squad.name })
                            }
                          >
                            <span className="truncate">{squad.name}</span>
                          </PickerItem>
                        ))}
                      </PickerSection>
                    ) : null}
                  </div>
                </PopoverContent>
              </Popover>
            </div>
          )}

          {previewFailed ? (
            <p role="alert" className="flex items-start gap-2 text-caption text-destructive">
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>
                {clientErrorMessage(previewQuery.error) ?? t(($) => $.wizard.load_failed)}
              </span>
            </p>
          ) : null}
          {error ? (
            <p role="alert" className="flex items-start gap-2 text-caption text-destructive">
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{error}</span>
            </p>
          ) : null}
        </div>

        <div className="flex shrink-0 items-center justify-end gap-2 border-t bg-muted/30 px-5 py-3">
          <Button type="button" variant="ghost" size="sm" disabled={saving} onClick={onClose}>
            {t(($) => $.save_dialog.cancel)}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={!canSave}
            onClick={() => {
              if (source) save.mutate(source);
            }}
          >
            {saving ? (
              <>
                <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                {t(($) => $.save_dialog.saving)}
              </>
            ) : (
              t(($) => $.save_dialog.save)
            )}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
