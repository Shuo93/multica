"use client";

import { useMemo, useState, type ChangeEvent, type KeyboardEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, ChevronDown, Loader2, Search, X } from "@multica/ui/icons";
import {
  ApiError,
  api,
  clientErrorMessage,
  errorCode,
  errorMessage,
  errorParams,
} from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { isRuntimeUsableForUser, runtimeDisplayName, runtimeListOptions } from "@multica/core/runtimes";
import {
  invalidateTemplateTargets,
  invalidateTemplates,
  templateDetailOptions,
  templateListOptions,
  type ApplyTemplateRequest,
  type TemplateApplyResponse,
  type TemplateKind,
  type TemplateRuntimeBinding,
} from "@multica/core/templates";
import { memberListOptions } from "@multica/core/workspace/queries";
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
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { ModelDropdown } from "../agents/components/model-dropdown";
import { RuntimePicker } from "../agents/components/runtime-picker";
import {
  PickerItem,
  PickerSection,
} from "../issues/components/pickers/property-picker";
import { AppLink, useNavigation } from "../navigation";
import { SettingsViewTabs } from "../settings/components/settings-layout";
import { TemplatePreview } from "../templates/components/template-preview";
import { codedErrorText, noticeText, type TemplatesT } from "../templates/template-messages";
import { useT } from "../i18n";

type WizardStep = 1 | 2 | 3;
type TemplateFilter = TemplateKind | "all";

interface ApplyFailure {
  step: WizardStep;
  text: string;
}

/** Maps a refused apply to the step that can fix it and a sentence to show there. */
export function applyFailure(err: unknown, t: TemplatesT): ApplyFailure {
  const code = errorCode(err);
  const params = errorParams(err);
  const serverMessage = errorMessage(err);
  const fallback = serverMessage ?? t(($) => $.wizard.errors.generic);
  if (code === "runtime_required" || code === "runtime_not_usable") {
    return { step: 3, text: codedErrorText(code, params, t) ?? fallback };
  }
  if (code === "skill_conflict" || code === "agent_name_conflict") {
    return { step: 2, text: codedErrorText(code, params, t) ?? fallback };
  }
  if (code === "template_invalid") {
    return { step: 1, text: t(($) => $.wizard.errors.template_invalid) };
  }
  const status = err instanceof ApiError ? err.status : 0;
  if (status === 404) {
    return { step: 1, text: serverMessage ?? t(($) => $.wizard.errors.not_found) };
  }
  if (status === 413) {
    return { step: 2, text: serverMessage ?? t(($) => $.wizard.errors.limit_exceeded) };
  }
  if (status === 422 || status === 502 || status === 503 || status === 504) {
    return { step: 2, text: serverMessage ?? t(($) => $.wizard.errors.generic) };
  }
  return { step: 3, text: clientErrorMessage(err) ?? t(($) => $.wizard.errors.generic) };
}

function skillStatusLabel(status: string, t: TemplatesT): string {
  if (status === "created") return t(($) => $.wizard.skill_status_created);
  if (status === "reused") return t(($) => $.wizard.skill_status_reused);
  if (status === "renamed") return t(($) => $.wizard.skill_status_renamed);
  return status;
}

const SECTION_LABEL_CLASS = "text-caption font-medium text-muted-foreground";
const LIST_CLASS = "divide-y divide-border rounded-lg border border-border";
const CHIP_CLASS = "shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground";

export function ApplyTemplateModal({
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

  const initialTemplateId =
    typeof data?.templateId === "string" ? data.templateId : "";
  const { data: templates = [], isPending: listPending, isError: listFailed } = useQuery(
    templateListOptions(wsId),
  );

  const [step, setStep] = useState<WizardStep>(initialTemplateId ? 2 : 1);
  const [filter, setFilter] = useState<TemplateFilter>(
    data?.kind === "agent" || data?.kind === "squad" ? data.kind : "all",
  );
  const [search, setSearch] = useState("");
  const [selectedId, setSelectedId] = useState(initialTemplateId);
  const [nameOverride, setNameOverride] = useState<string | null>(null);
  const [runtimeId, setRuntimeId] = useState("");
  const [model, setModel] = useState("");
  const [bindingsOn, setBindingsOn] = useState(false);
  const [bindings, setBindings] = useState<Record<string, string>>({});
  const [openBinding, setOpenBinding] = useState<string | null>(null);
  const [error, setError] = useState<ApplyFailure | null>(null);
  const [result, setResult] = useState<TemplateApplyResponse | null>(null);

  const detailQuery = useQuery(templateDetailOptions(wsId, selectedId));
  const detail = detailQuery.data?.id === selectedId ? detailQuery.data : null;

  const { userId } = useCurrentMember(wsId);
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: runtimes = [], isPending: runtimesPending } = useQuery(
    runtimeListOptions(wsId),
  );
  const usableRuntimes = useMemo(
    () =>
      runtimes.filter(
        (runtime) =>
          runtime.status === "online" &&
          runtime.provider !== "qoder_cloud" &&
          isRuntimeUsableForUser(runtime, userId),
      ),
    [runtimes, userId],
  );
  const runtimeReady = usableRuntimes.some((runtime) => runtime.id === runtimeId);
  const noRuntime = !runtimesPending && usableRuntimes.length === 0;

  const query = search.trim().toLowerCase();
  const visibleTemplates = templates.filter(
    (template) =>
      (filter === "all" || template.kind === filter) &&
      template.name.toLowerCase().includes(query),
  );
  const name = nameOverride ?? templates.find((template) => template.id === selectedId)?.name ?? "";

  const apply = useMutation({
    mutationFn: (request: ApplyTemplateRequest) => api.applyTemplate(selectedId, request),
    onSuccess: (response) => {
      invalidateTemplateTargets(queryClient, wsId);
      invalidateTemplates(queryClient, wsId);
      setError(null);
      setResult(response);
    },
    onError: (err) => {
      const failure = applyFailure(err, t);
      setError(failure);
      setStep(failure.step);
      if (failure.step === 1) invalidateTemplates(queryClient, wsId);
    },
  });
  const submitting = apply.isPending;

  const goTo = (next: WizardStep) => {
    setError(null);
    setStep(next);
  };

  const choose = (templateId: string) => {
    if (templateId !== selectedId) {
      setNameOverride(null);
      setBindingsOn(false);
      setBindings({});
    }
    setSelectedId(templateId);
  };

  const onListKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp" && event.key !== "Enter") return;
    const index = visibleTemplates.findIndex((template) => template.id === selectedId);
    if (event.key === "Enter") {
      if (index === -1) return;
      event.preventDefault();
      goTo(2);
      return;
    }
    event.preventDefault();
    const next =
      index === -1
        ? event.key === "ArrowDown"
          ? 0
          : visibleTemplates.length - 1
        : event.key === "ArrowDown"
          ? Math.min(index + 1, visibleTemplates.length - 1)
          : Math.max(index - 1, 0);
    const target = visibleTemplates[next];
    if (!target) return;
    choose(target.id);
    const options = event.currentTarget.querySelectorAll<HTMLElement>('[role="option"]');
    options[next]?.focus();
  };

  const submit = () => {
    if (!runtimeReady || name.trim() === "") return;
    const overrides: TemplateRuntimeBinding[] = [];
    if (bindingsOn) {
      for (const [handle, override] of Object.entries(bindings)) {
        if (usableRuntimes.some((runtime) => runtime.id === override)) {
          overrides.push({ handle, runtime_id: override });
        }
      }
    }
    apply.mutate({
      name: name.trim(),
      runtime_id: runtimeId,
      ...(model ? { model } : {}),
      ...(overrides.length > 0 ? { bindings: overrides } : {}),
      skill_conflict: "reuse",
      agent_name_conflict: "rename",
    });
  };

  const openCreated = () => {
    onClose();
    if (result?.squad?.id) navigation.push(paths.squadDetail(result.squad.id));
    else if (result?.agents[0]) navigation.push(paths.agentDetail(result.agents[0].id));
  };

  const agentMembers = (detail?.preview.members ?? []).filter((member) => !member.is_human);
  const canCreate = runtimeReady && name.trim() !== "";

  const stepLabel = (value: WizardStep) => {
    if (value === 1) return t(($) => $.wizard.steps.select);
    if (value === 2) return t(($) => $.wizard.steps.confirm);
    return t(($) => $.wizard.steps.runtime);
  };

  const kindLabel = (kind: TemplateKind) =>
    kind === "agent" ? t(($) => $.page.filter.agent) : t(($) => $.page.filter.squad);

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !submitting) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        showCloseButton={false}
        className="flex !h-[min(85%,52rem)] !w-full !max-w-5xl flex-col gap-0 overflow-hidden p-0"
      >
        <div className="flex shrink-0 items-center justify-between gap-3 border-b px-5 py-3">
          <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2">
            <DialogTitle className="text-title-sm font-medium">
              {t(($) => $.wizard.title)}
            </DialogTitle>
            {result ? null : (
              <ol className="flex items-center gap-3 text-caption">
                {([1, 2, 3] as const).map((value) => (
                  <li
                    key={value}
                    aria-current={step === value ? "step" : undefined}
                    className={cn(
                      "flex items-center gap-1.5",
                      step === value ? "font-medium text-foreground" : "text-muted-foreground",
                    )}
                  >
                    <span
                      className={cn(
                        "flex size-5 items-center justify-center rounded-full",
                        step === value ? "bg-primary text-primary-foreground" : "bg-muted",
                      )}
                    >
                      {value}
                    </span>
                    {stepLabel(value)}
                  </li>
                ))}
              </ol>
            )}
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            aria-label={t(($) => $.wizard.cancel)}
            className="rounded-sm p-1 text-faint-foreground transition-colors hover:bg-accent/60 hover:text-muted-foreground disabled:opacity-50"
          >
            <X className="size-3.5" />
          </button>
        </div>

        {result ? (
          <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4">
            <h3 className="text-body font-semibold">{t(($) => $.wizard.result_title)}</h3>
            {result.squad ? (
              <div>
                <div className={SECTION_LABEL_CLASS}>{t(($) => $.wizard.result_squad_label)}</div>
                <AppLink
                  href={paths.squadDetail(result.squad.id)}
                  onNavigateInPlace={onClose}
                  className="text-body underline-offset-4 hover:underline"
                >
                  {result.squad.name}
                </AppLink>
              </div>
            ) : null}
            <div>
              <div className={SECTION_LABEL_CLASS}>{t(($) => $.wizard.result_agents_label)}</div>
              <ul className="mt-1 space-y-1 text-body">
                {result.agents.map((agent) => (
                  <li key={agent.id} className="flex min-w-0 items-center gap-2">
                    <span className="truncate font-mono text-caption text-muted-foreground">
                      {agent.handle}
                    </span>
                    <AppLink
                      href={paths.agentDetail(agent.id)}
                      onNavigateInPlace={onClose}
                      className="truncate underline-offset-4 hover:underline"
                    >
                      {agent.name}
                    </AppLink>
                  </li>
                ))}
              </ul>
            </div>
            {result.skills.length > 0 ? (
              <div>
                <div className={SECTION_LABEL_CLASS}>{t(($) => $.wizard.result_skills_label)}</div>
                <ul className={cn("mt-1", LIST_CLASS)}>
                  {result.skills.map((skill, index) => (
                    <li key={`${skill.name}:${index}`} className="flex items-center gap-2 px-3 py-2">
                      <span className="min-w-0 flex-1 truncate font-mono text-label">{skill.name}</span>
                      <span className={CHIP_CLASS}>{skillStatusLabel(skill.status, t)}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
            {result.notices.length > 0 ? (
              <ul className="space-y-1 text-caption text-muted-foreground">
                {result.notices.map((notice, index) => (
                  <li key={`${notice.code}:${index}`}>{noticeText(notice, t)}</li>
                ))}
              </ul>
            ) : null}
          </div>
        ) : step === 1 ? (
          <div className="flex min-h-0 flex-1 flex-col sm:flex-row">
            <div className="flex w-full shrink-0 flex-col border-b sm:w-80 sm:border-r sm:border-b-0">
              <div className="space-y-2.5 border-b px-4 py-3">
                <SettingsViewTabs
                  label={t(($) => $.wizard.title)}
                  items={[
                    { value: "all", label: t(($) => $.page.filter.all) },
                    { value: "agent", label: t(($) => $.page.filter.agent) },
                    { value: "squad", label: t(($) => $.page.filter.squad) },
                  ]}
                  value={filter}
                  onChange={setFilter}
                />
                <div className="relative">
                  <Search
                    aria-hidden="true"
                    className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground"
                  />
                  <Input
                    type="search"
                    aria-label={t(($) => $.wizard.list_search)}
                    placeholder={t(($) => $.wizard.list_search)}
                    value={search}
                    onChange={(event) => setSearch(event.target.value)}
                    className="pl-8"
                  />
                </div>
              </div>
              <div
                role="listbox"
                aria-label={t(($) => $.wizard.steps.select)}
                onKeyDown={onListKeyDown}
                className="min-h-0 flex-1 overflow-y-auto p-1"
              >
                {listPending ? (
                  <div className="space-y-2 p-2">
                    <Skeleton className="h-10 w-full rounded-lg" />
                    <Skeleton className="h-10 w-full rounded-lg" />
                    <Skeleton className="h-10 w-full rounded-lg" />
                  </div>
                ) : listFailed ? (
                  <p role="alert" className="px-3 py-6 text-center text-caption text-destructive">
                    {t(($) => $.page.error_load)}
                  </p>
                ) : visibleTemplates.length === 0 ? (
                  <p className="px-3 py-6 text-center text-caption text-muted-foreground">
                    {t(($) => $.wizard.list_empty)}
                  </p>
                ) : (
                  visibleTemplates.map((template) => (
                    <button
                      key={template.id}
                      type="button"
                      role="option"
                      aria-selected={template.id === selectedId}
                      onClick={() => choose(template.id)}
                      className={cn(
                        "flex w-full flex-col items-start gap-0.5 rounded-md px-3 py-2 text-left text-body transition-colors hover:bg-accent/50",
                        template.id === selectedId && "bg-accent hover:bg-accent",
                      )}
                    >
                      <span className="max-w-full truncate font-medium">{template.name}</span>
                      <span className="max-w-full truncate text-caption text-muted-foreground">
                        {`${kindLabel(template.kind)} · ${t(($) => $.page.contents_agents, { count: template.member_count })} · ${t(($) => $.page.contents_skills, { count: template.skill_count })}`}
                      </span>
                    </button>
                  ))
                )}
              </div>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
              {detail ? (
                <TemplatePreview template={detail} />
              ) : selectedId === "" ? null : detailQuery.isError ? (
                <p role="alert" className="flex items-start gap-2 text-caption text-destructive">
                  <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                  <span>{t(($) => $.wizard.load_failed)}</span>
                </p>
              ) : (
                <div className="space-y-3">
                  <Skeleton className="h-4 w-24" />
                  <Skeleton className="h-32 w-full rounded-lg" />
                </div>
              )}
            </div>
          </div>
        ) : step === 2 ? (
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
            <div className="max-w-2xl space-y-5">
              <div className="max-w-md space-y-1.5">
                <Label htmlFor="apply-template-name" className="text-caption text-muted-foreground">
                  {t(($) => $.wizard.name_label)}
                </Label>
                <Input
                  id="apply-template-name"
                  autoFocus
                  value={name}
                  onChange={(event: ChangeEvent<HTMLInputElement>) =>
                    setNameOverride(event.target.value)
                  }
                  className="mt-1"
                />
              </div>
              {detail ? (
                <TemplatePreview template={detail} />
              ) : detailQuery.isError ? (
                <p role="alert" className="flex items-start gap-2 text-caption text-destructive">
                  <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                  <span>{t(($) => $.wizard.load_failed)}</span>
                </p>
              ) : (
                <Skeleton className="h-32 w-full rounded-lg" />
              )}
            </div>
          </div>
        ) : (
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
            <div className="max-w-2xl space-y-5">
              {noRuntime ? (
                <div className="flex items-start justify-between gap-3 rounded-md border border-border bg-muted/30 px-3 py-2.5 text-caption text-muted-foreground">
                  <span>{t(($) => $.wizard.runtime_none)}</span>
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    className="shrink-0"
                    onClick={() => {
                      onClose();
                      navigation.push(paths.runtimes());
                    }}
                  >
                    {t(($) => $.wizard.runtime_none_cta)}
                  </Button>
                </div>
              ) : (
                <>
                  <div className="grid gap-4 sm:grid-cols-2">
                    <RuntimePicker
                      label={t(($) => $.wizard.runtime_label)}
                      runtimes={usableRuntimes}
                      runtimesLoading={runtimesPending}
                      members={members}
                      currentUserId={userId}
                      selectedRuntimeId={runtimeId}
                      onSelect={setRuntimeId}
                      disabled={submitting}
                    />
                    <ModelDropdown
                      label={t(($) => $.wizard.model_label)}
                      runtimeId={runtimeReady ? runtimeId : null}
                      runtimeOnline={runtimeReady}
                      value={model}
                      onChange={setModel}
                      disabled={!runtimeReady || submitting}
                    />
                  </div>
                  {detail?.kind === "squad" && agentMembers.length > 0 ? (
                    <div className="space-y-3">
                      <label className="flex items-center gap-2 text-body">
                        <Checkbox
                          checked={bindingsOn}
                          disabled={submitting}
                          onCheckedChange={(checked) => {
                            setBindingsOn(checked === true);
                            setBindings({});
                          }}
                        />
                        {t(($) => $.wizard.bindings_toggle)}
                      </label>
                      {bindingsOn ? (
                        <ul className="space-y-2">
                          {agentMembers.map((member) => {
                            const override = usableRuntimes.find(
                              (runtime) => runtime.id === bindings[member.handle],
                            );
                            return (
                              <li
                                key={member.handle}
                                className="flex items-center gap-3 rounded-lg border border-border px-3 py-2"
                              >
                                <span className="min-w-0 flex-1 truncate">
                                  <span className="font-mono text-label">{member.handle}</span>
                                  {member.role ? (
                                    <span className="text-caption text-muted-foreground">
                                      {` · ${member.role}`}
                                    </span>
                                  ) : null}
                                </span>
                                <Popover
                                  open={openBinding === member.handle}
                                  onOpenChange={(next) => setOpenBinding(next ? member.handle : null)}
                                >
                                  <PopoverTrigger
                                    disabled={submitting}
                                    className="flex min-w-0 max-w-56 items-center gap-2 rounded-lg border border-border bg-background px-2.5 py-1.5 text-left text-label transition-colors hover:bg-muted disabled:pointer-events-none disabled:opacity-50"
                                  >
                                    <span className="min-w-0 flex-1 truncate">
                                      {override
                                        ? runtimeDisplayName(override)
                                        : t(($) => $.wizard.bindings_default)}
                                    </span>
                                    <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
                                  </PopoverTrigger>
                                  <PopoverContent align="end" className="w-64 p-1">
                                    <PickerItem
                                      selected={!override}
                                      onClick={() => {
                                        setBindings((current) => {
                                          const next = { ...current };
                                          delete next[member.handle];
                                          return next;
                                        });
                                        setOpenBinding(null);
                                      }}
                                    >
                                      <span className="truncate">{t(($) => $.wizard.bindings_default)}</span>
                                    </PickerItem>
                                    {usableRuntimes.length > 0 ? (
                                      <PickerSection label={t(($) => $.wizard.runtime_label)}>
                                        {usableRuntimes.map((runtime) => (
                                          <PickerItem
                                            key={runtime.id}
                                            selected={override?.id === runtime.id}
                                            onClick={() => {
                                              setBindings((current) => ({
                                                ...current,
                                                [member.handle]: runtime.id,
                                              }));
                                              setOpenBinding(null);
                                            }}
                                          >
                                            <span className="truncate">{runtimeDisplayName(runtime)}</span>
                                          </PickerItem>
                                        ))}
                                      </PickerSection>
                                    ) : null}
                                  </PopoverContent>
                                </Popover>
                              </li>
                            );
                          })}
                        </ul>
                      ) : null}
                    </div>
                  ) : null}
                </>
              )}
            </div>
          </div>
        )}

        {error && !result ? (
          <p
            role="alert"
            className="mx-5 mb-3 flex shrink-0 items-start gap-2 rounded-md bg-destructive/10 px-3 py-2 text-caption text-destructive"
          >
            <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
            <span>{error.text}</span>
          </p>
        ) : null}

        <div className="flex shrink-0 items-center justify-between gap-2 border-t bg-muted/30 px-5 py-3">
          {result ? (
            <>
              <Button type="button" variant="outline" size="sm" onClick={openCreated}>
                {result.squad ? t(($) => $.wizard.result_open_squad) : t(($) => $.wizard.result_open_agent)}
              </Button>
              <Button type="button" size="sm" onClick={onClose}>
                {t(($) => $.wizard.result_done)}
              </Button>
            </>
          ) : (
            <>
              <Button type="button" variant="ghost" size="sm" disabled={submitting} onClick={onClose}>
                {t(($) => $.wizard.cancel)}
              </Button>
              <div className="flex items-center gap-2">
                {step !== 1 ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={submitting}
                    onClick={() => goTo(step === 3 ? 2 : 1)}
                  >
                    {t(($) => $.wizard.back)}
                  </Button>
                ) : null}
                {step !== 3 ? (
                  <Button
                    type="button"
                    size="sm"
                    disabled={submitting || !detail || (step === 2 && name.trim() === "")}
                    onClick={() => goTo(step === 1 ? 2 : 3)}
                  >
                    {t(($) => $.wizard.next)}
                  </Button>
                ) : (
                  <Button
                    type="button"
                    size="sm"
                    disabled={submitting || !canCreate}
                    onClick={submit}
                  >
                    {submitting ? (
                      <>
                        <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                        {t(($) => $.wizard.creating)}
                      </>
                    ) : (
                      t(($) => $.wizard.create)
                    )}
                  </Button>
                )}
              </div>
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
