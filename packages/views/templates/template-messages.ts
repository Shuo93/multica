import type { TemplateNotice } from "@multica/core/templates";
import type { useT } from "../i18n";

export type TemplatesT = ReturnType<typeof useT<"templates">>["t"];

type CodedErrorCode =
  | "runtime_required"
  | "runtime_not_usable"
  | "skill_conflict"
  | "agent_name_conflict";

function paramString(params: Record<string, unknown>, key: string): string | undefined {
  const value = params[key];
  return typeof value === "string" && value.length > 0 ? value : undefined;
}

function paramList(params: Record<string, unknown>, key: string): string[] | undefined {
  const value = params[key];
  if (!Array.isArray(value) || value.length === 0) return undefined;
  const items: string[] = [];
  for (const item of value) {
    if (typeof item !== "string" || item.length === 0) return undefined;
    items.push(item);
  }
  return items;
}

function paramCount(params: Record<string, unknown>): number | undefined {
  const value = params.count;
  return typeof value === "number" && Number.isInteger(value) && value >= 0 ? value : undefined;
}

function quoted(item: string): string {
  return `"${item}"`;
}

function quotedList(items: string[], t: TemplatesT): string {
  return items.map(quoted).join(t(($) => $.list_separator));
}

/** Label of one member: its name with its handle in parentheses, or its handle alone when `params` carry no name. */
function memberLabel(params: Record<string, unknown>, t: TemplatesT): string | undefined {
  const handle = paramString(params, "handle");
  if (!handle) return undefined;
  const name = paramString(params, "name");
  return name ? t(($) => $.member_with_handle, { name, handle }) : quoted(handle);
}

/** Label of member handles: the names with the handles in parentheses, or the handles alone when `params` carry no matching names. */
function membersLabel(params: Record<string, unknown>, t: TemplatesT): string | undefined {
  const handles = paramList(params, "handles");
  if (!handles) return undefined;
  const names = paramList(params, "names");
  if (!names || names.length !== handles.length) return quotedList(handles, t);
  return t(($) => $.members_with_handles, {
    names: quotedList(names, t),
    handles: quotedList(handles, t),
  });
}

/** Sentence for a coded refusal from the language pack; undefined when `params` lack a value the sentence needs. */
export function codedErrorText(
  code: CodedErrorCode,
  params: Record<string, unknown> | undefined,
  t: TemplatesT,
): string | undefined {
  if (!params) return undefined;
  switch (code) {
    case "runtime_required": {
      const members = membersLabel(params, t);
      return members ? t(($) => $.wizard.errors.runtime_required, { members }) : undefined;
    }
    case "runtime_not_usable": {
      const member = memberLabel(params, t);
      return member ? t(($) => $.wizard.errors.runtime_not_usable, { member }) : undefined;
    }
    case "skill_conflict": {
      const name = paramString(params, "name");
      return name ? t(($) => $.wizard.errors.skill_conflict, { name }) : undefined;
    }
    case "agent_name_conflict": {
      const name = paramString(params, "name");
      return name ? t(($) => $.wizard.errors.agent_name_conflict, { name }) : undefined;
    }
  }
}

function noticeSentence(
  code: string,
  params: Record<string, unknown>,
  t: TemplatesT,
): string | undefined {
  switch (code) {
    case "member_inaccessible": {
      const count = paramCount(params);
      return count === undefined
        ? undefined
        : t(($) => $.notices.member_inaccessible, { count });
    }
    case "member_archived": {
      const names = paramList(params, "names");
      const handles = paramList(params, "handles");
      return names && handles
        ? t(($) => $.notices.member_archived, {
            names: quotedList(names, t),
            handles: quotedList(handles, t),
          })
        : undefined;
    }
    case "skill_restricted": {
      const count = paramCount(params);
      return count === undefined ? undefined : t(($) => $.notices.skill_restricted, { count });
    }
    case "secrets_excluded": {
      const member = memberLabel(params, t);
      const fields = paramList(params, "fields");
      return member && fields
        ? t(($) => $.notices.secrets_excluded, { member, fields: quotedList(fields, t) })
        : undefined;
    }
    case "human_slot_skipped": {
      const handle = paramString(params, "handle");
      const role = paramString(params, "role");
      return handle && role ? t(($) => $.notices.human_slot_skipped, { handle, role }) : undefined;
    }
    case "agent_renamed": {
      const from = paramString(params, "from");
      const to = paramString(params, "to");
      return from && to ? t(($) => $.notices.agent_renamed, { from, to }) : undefined;
    }
    case "skill_reused": {
      const name = paramString(params, "name");
      return name ? t(($) => $.notices.skill_reused, { name }) : undefined;
    }
    case "skill_renamed": {
      const from = paramString(params, "from");
      const to = paramString(params, "to");
      return from && to ? t(($) => $.notices.skill_renamed, { from, to }) : undefined;
    }
    case "secret_fields_absent": {
      const member = memberLabel(params, t);
      const fields = paramList(params, "fields");
      return member && fields
        ? t(($) => $.notices.secret_fields_absent, { member, fields: quotedList(fields, t) })
        : undefined;
    }
    case "leader_defaulted": {
      const member = memberLabel(params, t);
      return member ? t(($) => $.notices.leader_defaulted, { member }) : undefined;
    }
  }
  return undefined;
}

/** Text to show for a notice: the language pack's sentence, or the server's message when `params` are missing. */
export function noticeText(notice: TemplateNotice, t: TemplatesT): string {
  return noticeSentence(notice.code, notice.params, t) ?? notice.message;
}
