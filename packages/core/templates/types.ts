export type TemplateKind = "agent" | "squad";

export type TemplateSourceType = "agent" | "squad" | "file";

export interface TemplateCreator {
  id: string;
  name: string;
}

export interface TemplateSummary {
  id: string;
  kind: TemplateKind;
  name: string;
  description: string;
  source_type: TemplateSourceType;
  source_id: string | null;
  source_name: string | null;
  member_count: number;
  skill_count: number;
  size_bytes: number;
  applied_count: number;
  created_by: TemplateCreator;
  created_at: string;
  updated_at: string;
  last_applied_at: string | null;
}

export interface TemplatePreviewMember {
  handle: string;
  name: string;
  role: string;
  is_leader: boolean;
  is_human: boolean;
  instructions: string;
  skill_refs: string[];
  secret_fields: string[];
}

export interface TemplatePreviewSkill {
  name: string;
  description: string;
  source: "bundled" | "url";
}

export interface TemplatePreview {
  handoff_mode: "leader" | "direct";
  instructions: string;
  members: TemplatePreviewMember[];
  skills: TemplatePreviewSkill[];
}

export interface TemplateDetail extends TemplateSummary {
  preview: TemplatePreview;
}

export interface TemplateNotice {
  code: string;
  message: string;
  params: Record<string, unknown>;
}

export interface TemplateWriteResponse {
  template: TemplateDetail;
  notices: TemplateNotice[];
}

export interface SaveTemplateRequest {
  kind: TemplateKind;
  source_id: string;
  name?: string;
  description?: string;
}

export interface UpdateTemplateRequest {
  name?: string;
  description?: string;
}

export interface TemplateRuntimeBinding {
  handle: string;
  runtime_id: string;
  model?: string;
}

export interface ApplyTemplateRequest {
  name?: string;
  runtime_id: string;
  model?: string;
  bindings?: TemplateRuntimeBinding[];
  skill_conflict?: "reuse" | "rename" | "fail";
  agent_name_conflict?: "rename" | "fail";
}

export interface TemplateApplyResponse {
  kind: TemplateKind;
  squad: { id: string; name: string } | null;
  agents: Array<{ handle: string; id: string; name: string }>;
  skills: Array<{ name: string; status: string }>;
  notices: TemplateNotice[];
}

export interface TemplateExportResult {
  blob: Blob;
  filename: string;
}
