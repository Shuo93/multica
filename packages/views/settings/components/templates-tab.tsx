"use client";

import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type ReactNode,
} from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  Download,
  LayoutTemplate,
  Loader2,
  MoreHorizontal,
  Pencil,
  Search,
  Trash2,
  Upload,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { api, clientErrorMessage } from "@multica/core/api";
import {
  AGENT_DESCRIPTION_MAX_LENGTH,
  agentDescriptionLength,
  isAgentDescriptionWithinLimit,
} from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import { useModalStore } from "@multica/core/modals";
import { useCurrentMember } from "@multica/core/permissions";
import {
  invalidateTemplates,
  templateDetailOptions,
  templateListOptions,
  type TemplateKind,
  type TemplateSummary,
} from "@multica/core/templates";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { cn } from "@multica/ui/lib/utils";
import { CharCounter } from "../../agents/components/char-counter";
import { useTimeAgo, useT } from "../../i18n";
import { CollectionPageState } from "../../layout/collection-page";
import { useNavigation } from "../../navigation";
import { TemplatePreview } from "../../templates/components/template-preview";
import type { TemplatesT } from "../../templates/template-messages";
import {
  CatalogHeader,
  CatalogRow,
  CatalogRows,
  CatalogTable,
} from "./catalog-table";
import { SettingsTab, SettingsViewTabs } from "./settings-layout";

const MAX_IMPORT_BYTES = 16 * 1024 * 1024;
const CATALOG_COLUMNS =
  "minmax(7rem,1.4fr) 3.5rem minmax(8rem,1fr) minmax(6.5rem,1fr) 4.5rem 8rem";
const NO_TEMPLATES: TemplateSummary[] = [];

type TemplateFilter = TemplateKind | "all";

function triggerBlobDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function kindLabel(kind: string, t: TemplatesT): string {
  if (kind === "agent") return t(($) => $.page.kind.agent);
  if (kind === "squad") return t(($) => $.page.kind.squad);
  return kind;
}

function sourceLabel(template: TemplateSummary, t: TemplatesT): string {
  if (template.source_type === "agent") {
    return template.source_name
      ? t(($) => $.page.source_agent, { name: template.source_name })
      : t(($) => $.page.kind.agent);
  }
  if (template.source_type === "squad") {
    return template.source_name
      ? t(($) => $.page.source_squad, { name: template.source_name })
      : t(($) => $.page.kind.squad);
  }
  return t(($) => $.page.source_file);
}

function contentsLabel(template: TemplateSummary, t: TemplatesT): string {
  return `${t(($) => $.page.contents_agents, { count: template.member_count })} · ${t(($) => $.page.contents_skills, { count: template.skill_count })}`;
}

export function TemplatesTab() {
  const { t } = useT("templates");
  const { t: tCommon } = useT("common");
  const timeAgo = useTimeAgo();
  const wsId = useWorkspaceId();
  const navigation = useNavigation();
  const queryClient = useQueryClient();
  const { userId, role } = useCurrentMember(wsId);

  const scopeParam = navigation.searchParams.get("scope");
  const scope: TemplateFilter =
    scopeParam === "agent" || scopeParam === "squad" ? scopeParam : "all";
  const selectedId = navigation.searchParams.get("select") ?? "";

  const [search, setSearch] = useState("");
  const [previewId, setPreviewId] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<TemplateSummary | null>(null);
  const [renameName, setRenameName] = useState("");
  const [renameDescription, setRenameDescription] = useState("");
  const [renameError, setRenameError] = useState("");
  const [deleting, setDeleting] = useState<TemplateSummary | null>(null);
  const [exportingId, setExportingId] = useState<string | null>(null);
  const [importing, setImporting] = useState(false);

  const fileInputRef = useRef<HTMLInputElement>(null);
  const rowRefs = useRef(new Map<string, HTMLButtonElement>());
  const openedForRef = useRef("");

  const listQuery = useQuery(templateListOptions(wsId));
  const templates = listQuery.data ?? NO_TEMPLATES;
  const previewQuery = useQuery(templateDetailOptions(wsId, previewId ?? ""));
  const previewed = previewQuery.data?.id === previewId ? previewQuery.data : null;

  const writeParams = (change: (params: URLSearchParams) => void) => {
    const params = new URLSearchParams(navigation.searchParams);
    change(params);
    navigation.replace(`${navigation.pathname}?${params.toString()}`);
  };

  useEffect(() => {
    if (selectedId === "") {
      openedForRef.current = "";
      return;
    }
    if (openedForRef.current === selectedId) return;
    const row = rowRefs.current.get(selectedId);
    if (!row) return;
    openedForRef.current = selectedId;
    row.scrollIntoView?.({ block: "nearest" });
    setPreviewId(selectedId);
  }, [selectedId, templates]);

  const query = search.trim().toLowerCase();
  const hasNarrowing = scope !== "all" || query !== "";
  const rows = useMemo(
    () =>
      templates.filter(
        (template) =>
          (scope === "all" || template.kind === scope) &&
          template.name.toLowerCase().includes(query),
      ),
    [query, scope, templates],
  );
  const counts = {
    all: templates.length,
    agent: templates.filter((template) => template.kind === "agent").length,
    squad: templates.filter((template) => template.kind === "squad").length,
  };
  const canManage = (template: TemplateSummary) =>
    role === "owner" || role === "admin" || template.created_by.id === userId;

  const openPreview = (templateId: string) => {
    openedForRef.current = templateId;
    setPreviewId(templateId);
    writeParams((params) => params.set("select", templateId));
  };

  const closePreview = () => {
    setPreviewId(null);
    if (navigation.searchParams.has("select")) {
      writeParams((params) => params.delete("select"));
    }
  };

  const setScope = (next: TemplateFilter) =>
    writeParams((params) => {
      if (next === "all") params.delete("scope");
      else params.set("scope", next);
    });

  const resetNarrowing = () => {
    setSearch("");
    setScope("all");
  };

  const handleFilePicked = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    event.target.value = "";
    if (!file) return;
    if (file.size > MAX_IMPORT_BYTES) {
      toast.error(t(($) => $.page.import_too_large));
      return;
    }
    setImporting(true);
    try {
      const result = await api.importTemplate(file);
      invalidateTemplates(queryClient, wsId);
      toast.success(t(($) => $.page.import_toast, { name: result.template.name }));
      writeParams((params) => {
        params.delete("scope");
        params.set("select", result.template.id);
      });
    } catch (err) {
      toast.error(clientErrorMessage(err) ?? t(($) => $.page.import_failed_toast));
    } finally {
      setImporting(false);
    }
  };

  const exportTemplate = async (template: TemplateSummary) => {
    setExportingId(template.id);
    try {
      const { blob, filename } = await api.exportTemplate(template.id);
      triggerBlobDownload(blob, filename);
      toast.success(t(($) => $.page.export_toast, { name: template.name }));
    } catch (err) {
      toast.error(clientErrorMessage(err) ?? t(($) => $.page.export_failed_toast));
    } finally {
      setExportingId(null);
    }
  };

  const openRename = (template: TemplateSummary) => {
    setRenaming(template);
    setRenameName(template.name);
    setRenameDescription(template.description);
    setRenameError("");
  };

  const rename = useMutation({
    mutationFn: (template: TemplateSummary) =>
      api.updateTemplate(template.id, {
        name: renameName.trim(),
        description: renameDescription.trim(),
      }),
    onSuccess: () => {
      invalidateTemplates(queryClient, wsId);
      toast.success(t(($) => $.rename_dialog.saved_toast));
      setRenaming(null);
    },
    onError: (err) => {
      setRenameError(clientErrorMessage(err) ?? t(($) => $.rename_dialog.save_failed_toast));
    },
  });

  const remove = useMutation({
    mutationFn: (template: TemplateSummary) => api.deleteTemplate(template.id),
    onSuccess: (_result, template) => {
      invalidateTemplates(queryClient, wsId);
      toast.success(t(($) => $.delete_dialog.deleted_toast, { name: template.name }));
      setDeleting(null);
    },
    onError: (err) => {
      toast.error(clientErrorMessage(err) ?? t(($) => $.delete_dialog.delete_failed_toast));
    },
  });

  const state: ReactNode = listQuery.isPending ? (
    <div className="space-y-2 p-4">
      <Skeleton className="h-12 w-full rounded-lg" />
      <Skeleton className="h-12 w-full rounded-lg" />
      <Skeleton className="h-12 w-full rounded-lg" />
    </div>
  ) : listQuery.isError ? (
    <CollectionPageState
      className="border border-dashed"
      tone="destructive"
      role="alert"
      icon={AlertCircle}
      title={t(($) => $.page.error_load)}
      actions={
        <Button type="button" variant="outline" size="sm" onClick={() => void listQuery.refetch()}>
          {t(($) => $.page.retry)}
        </Button>
      }
    />
  ) : rows.length === 0 ? (
    hasNarrowing ? (
      <CollectionPageState
        className="border border-dashed"
        size="compact"
        icon={Search}
        title={t(($) => $.page.no_matches)}
        actions={
          <Button type="button" variant="outline" size="sm" onClick={resetNarrowing}>
            {t(($) => $.page.no_matches_reset)}
          </Button>
        }
      />
    ) : (
      <CollectionPageState
        className="border border-dashed"
        icon={LayoutTemplate}
        title={t(($) => $.page.empty_title)}
        description={t(($) => $.page.empty_description)}
        actions={
          <>
            <Button
              type="button"
              size="sm"
              disabled={importing}
              onClick={() => fileInputRef.current?.click()}
            >
              {t(($) => $.page.import_button)}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => useModalStore.getState().open("save-template")}
            >
              {t(($) => $.page.save_button)}
            </Button>
          </>
        }
      />
    )
  ) : (
    <CatalogTable columns={CATALOG_COLUMNS}>
      <CatalogHeader>
        <span>{t(($) => $.page.columns.name)}</span>
        <span>{t(($) => $.page.columns.kind)}</span>
        <span>{t(($) => $.page.columns.contents)}</span>
        <span>{t(($) => $.page.columns.source)}</span>
        <span>{t(($) => $.page.columns.usage)}</span>
        <span />
      </CatalogHeader>
      <CatalogRows>
        {rows.map((template) => (
          <CatalogRow
            key={template.id}
            className={cn(template.id === selectedId && "bg-surface-selected")}
            name={
              <button
                type="button"
                ref={(element) => {
                  if (element) rowRefs.current.set(template.id, element);
                  else rowRefs.current.delete(template.id);
                }}
                onClick={() => openPreview(template.id)}
                className="block max-w-full truncate text-left text-body font-medium hover:underline"
              >
                {template.name}
              </button>
            }
            meta={
              <>
                <span className="truncate">{kindLabel(template.kind, t)}</span>
                <span className="truncate">{contentsLabel(template, t)}</span>
                <span className="truncate">{sourceLabel(template, t)}</span>
                <span
                  className="tabular-nums"
                  title={template.last_applied_at ? timeAgo(template.last_applied_at) : undefined}
                >
                  {template.applied_count}
                </span>
                <span className="flex items-center gap-1.5">
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    onClick={() =>
                      useModalStore.getState().open("apply-template", {
                        templateId: template.id,
                      })
                    }
                  >
                    {t(($) => $.page.use_action)}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    disabled={exportingId !== null}
                    onClick={() => void exportTemplate(template)}
                  >
                    {exportingId === template.id ? (
                      <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
                    ) : (
                      <Download className="size-3" />
                    )}
                    {t(($) => $.page.export_action)}
                  </Button>
                </span>
              </>
            }
            menu={
              canManage(template) ? (
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <IconButton variant="ghost" size="icon-sm" label={tCommon(($) => $.more_actions)}>
                        <MoreHorizontal className="size-4" />
                      </IconButton>
                    }
                  />
                  <DropdownMenuContent align="end">
                    <DropdownMenuItem onClick={() => openRename(template)}>
                      <Pencil className="size-4" />
                      {t(($) => $.page.rename_action)}
                    </DropdownMenuItem>
                    <DropdownMenuItem variant="destructive" onClick={() => setDeleting(template)}>
                      <Trash2 className="size-4" />
                      {t(($) => $.page.delete_action)}
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              ) : null
            }
          />
        ))}
      </CatalogRows>
    </CatalogTable>
  );

  return (
    <SettingsTab
      title={t(($) => $.page.title)}
      description={t(($) => $.page.description)}
      scope="workspace"
      actions={
        <>
          <input
            ref={fileInputRef}
            type="file"
            accept=".squad,.zip,application/zip"
            className="sr-only"
            tabIndex={-1}
            aria-hidden
            onChange={(event) => void handleFilePicked(event)}
          />
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={importing}
            onClick={() => fileInputRef.current?.click()}
          >
            {importing ? (
              <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
            ) : (
              <Upload className="size-3.5" />
            )}
            {t(($) => $.page.import_button)}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => useModalStore.getState().open("save-template")}
          >
            {t(($) => $.page.save_button)}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <SettingsViewTabs
            label={t(($) => $.page.title)}
            items={[
              { value: "all", label: t(($) => $.page.filter.all), count: counts.all },
              { value: "agent", label: t(($) => $.page.filter.agent), count: counts.agent },
              { value: "squad", label: t(($) => $.page.filter.squad), count: counts.squad },
            ]}
            value={scope}
            onChange={setScope}
          />
          <div className="relative w-full sm:w-64">
            <Search
              aria-hidden="true"
              className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground"
            />
            <Input
              type="search"
              aria-label={t(($) => $.page.search_placeholder)}
              placeholder={t(($) => $.page.search_placeholder)}
              value={search}
              onChange={(event: ChangeEvent<HTMLInputElement>) => setSearch(event.target.value)}
              className="pl-8"
            />
          </div>
        </div>
        {state}
      </div>

      <Dialog
        open={previewId !== null}
        onOpenChange={(next) => {
          if (!next) closePreview();
        }}
      >
        <DialogContent className="flex !h-auto !max-h-[85%] !w-full !max-w-[560px] flex-col gap-0 overflow-hidden p-0">
          <div className="shrink-0 border-b pr-10 pl-5 pt-4 pb-3">
            <DialogTitle className="truncate text-title-sm font-medium">
              {previewed?.name ?? t(($) => $.preview.title)}
            </DialogTitle>
            {previewed ? (
              <p className="mt-0.5 truncate text-caption text-muted-foreground">
                {`${kindLabel(previewed.kind, t)} · ${contentsLabel(previewed, t)}`}
              </p>
            ) : null}
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
            {previewed ? (
              <TemplatePreview template={previewed} />
            ) : previewQuery.isError ? (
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
        </DialogContent>
      </Dialog>

      <Dialog
        open={renaming !== null}
        onOpenChange={(next) => {
          if (!next && !rename.isPending) setRenaming(null);
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t(($) => $.rename_dialog.title)}</DialogTitle>
          </DialogHeader>
          <div className="space-y-4">
            <div className="space-y-1.5">
              <Label htmlFor="template-rename-name" className="text-caption text-muted-foreground">
                {t(($) => $.rename_dialog.name_label)}
              </Label>
              <Input
                id="template-rename-name"
                autoFocus
                value={renameName}
                disabled={rename.isPending}
                onChange={(event: ChangeEvent<HTMLInputElement>) => setRenameName(event.target.value)}
                className="mt-1"
              />
            </div>
            <div className="space-y-1.5">
              <Label
                htmlFor="template-rename-description"
                className="text-caption text-muted-foreground"
              >
                {t(($) => $.rename_dialog.description_label)}
              </Label>
              <Textarea
                id="template-rename-description"
                rows={3}
                value={renameDescription}
                disabled={rename.isPending}
                maxLength={AGENT_DESCRIPTION_MAX_LENGTH}
                onChange={(event: ChangeEvent<HTMLTextAreaElement>) =>
                  setRenameDescription(event.target.value)
                }
                className="mt-1 field-sizing-fixed resize-y"
              />
              <CharCounter
                length={agentDescriptionLength(renameDescription)}
                max={AGENT_DESCRIPTION_MAX_LENGTH}
              />
            </div>
            {renameError ? (
              <p role="alert" className="text-caption text-destructive">
                {renameError}
              </p>
            ) : null}
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={rename.isPending}
              onClick={() => setRenaming(null)}
            >
              {t(($) => $.rename_dialog.cancel)}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={
                rename.isPending ||
                renameName.trim() === "" ||
                !isAgentDescriptionWithinLimit(renameDescription)
              }
              onClick={() => {
                if (renaming) rename.mutate(renaming);
              }}
            >
              {rename.isPending ? (
                <>
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                  {t(($) => $.rename_dialog.saving)}
                </>
              ) : (
                t(($) => $.rename_dialog.save)
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog
        open={deleting !== null}
        onOpenChange={(next) => {
          if (!next) setDeleting(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <div className="flex items-start gap-3">
              <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-destructive/10">
                <AlertCircle className="h-5 w-5 text-destructive" />
              </div>
              <div className="min-w-0 flex-1">
                <AlertDialogTitle className="break-all">
                  {t(($) => $.delete_dialog.title, { name: deleting?.name ?? "" })}
                </AlertDialogTitle>
                <AlertDialogDescription>
                  {t(($) => $.delete_dialog.description)}
                </AlertDialogDescription>
              </div>
            </div>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.delete_dialog.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={() => {
                if (deleting) remove.mutate(deleting);
              }}
            >
              {t(($) => $.delete_dialog.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
