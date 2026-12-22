"use client";

import { useState } from "react";
import { Crown } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import type { TemplateDetail, TemplatePreviewSkill } from "@multica/core/templates";
import { RichContent } from "../../rich-content";
import { useT } from "../../i18n";

const SECTION_LABEL_CLASS = "text-caption font-medium text-muted-foreground";
const LIST_CLASS = "mt-1.5 divide-y divide-border rounded-lg border border-border";
const CHIP_CLASS = "shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground";

function skillSourceLabel(
  skill: TemplatePreviewSkill,
  bundled: string,
  external: string,
): string {
  return skill.source === "url" ? external : bundled;
}

/** Read-only view of what a template contains: members, skills and instructions. */
export function TemplatePreview({
  template,
  className,
}: {
  template: TemplateDetail;
  className?: string;
}) {
  const { t } = useT("templates");
  const [showInstructions, setShowInstructions] = useState(false);

  const { preview } = template;
  const isSquad = template.kind === "squad";
  const agentMember = isSquad
    ? null
    : (preview.members.find((member) => !member.is_human) ?? null);
  const instructions = isSquad ? preview.instructions : (agentMember?.instructions ?? "");

  return (
    <div className={cn("min-w-0 space-y-4", className)}>
      {template.description ? (
        <section>
          <h3 className={SECTION_LABEL_CLASS}>{t(($) => $.preview.description_label)}</h3>
          <p className="mt-1 whitespace-pre-wrap break-words text-body">{template.description}</p>
        </section>
      ) : null}

      {isSquad ? (
        <section>
          <h3 className={SECTION_LABEL_CLASS}>{t(($) => $.preview.handoff_label)}</h3>
          <p className="mt-1 text-body">
            {preview.handoff_mode === "direct"
              ? t(($) => $.preview.handoff_direct)
              : t(($) => $.preview.handoff_leader)}
          </p>
        </section>
      ) : null}

      {isSquad && preview.members.length > 0 ? (
        <section>
          <h3 className={SECTION_LABEL_CLASS}>
            {t(($) => $.preview.members_label, { count: preview.members.length })}
          </h3>
          <ul className={LIST_CLASS}>
            {preview.members.map((member) => {
              const name = member.is_human ? "" : member.name;
              return (
                <li
                  key={member.handle}
                  className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-3 py-2"
                >
                  <span
                    className={cn(
                      "min-w-0 truncate text-label font-medium",
                      !name && "font-mono",
                    )}
                  >
                    {name || member.handle}
                  </span>
                  {name ? (
                    <span className="min-w-0 truncate font-mono text-caption text-muted-foreground">
                      {member.handle}
                    </span>
                  ) : null}
                  {member.role ? (
                    <span className="min-w-0 truncate text-caption text-muted-foreground">
                      {member.role}
                    </span>
                  ) : null}
                  {member.is_leader ? (
                    <span className={cn(CHIP_CLASS, "inline-flex items-center gap-0.5 text-foreground")}>
                      <Crown className="size-2.5" aria-hidden="true" />
                      {t(($) => $.preview.leader_chip)}
                    </span>
                  ) : null}
                  {member.is_human ? (
                    <span className={CHIP_CLASS}>{t(($) => $.preview.human_chip)}</span>
                  ) : null}
                </li>
              );
            })}
          </ul>
        </section>
      ) : null}

      {preview.skills.length > 0 ? (
        <section>
          <h3 className={SECTION_LABEL_CLASS}>
            {t(($) => $.preview.skills_label, { count: preview.skills.length })}
          </h3>
          <ul className={LIST_CLASS}>
            {preview.skills.map((skill, index) => (
              <li key={`${skill.name}:${index}`} className="flex min-w-0 items-center gap-2 px-3 py-2">
                <span className="truncate font-mono text-label">{skill.name}</span>
                {skill.description ? (
                  <span className="min-w-0 flex-1 truncate text-caption text-muted-foreground">
                    {skill.description}
                  </span>
                ) : (
                  <span className="flex-1" />
                )}
                <span className={CHIP_CLASS}>
                  {skillSourceLabel(
                    skill,
                    t(($) => $.preview.skill_source_bundled),
                    t(($) => $.preview.skill_source_url),
                  )}
                </span>
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      {instructions ? (
        <section>
          <div className="flex min-w-0 items-center justify-between gap-2">
            <h3 className={SECTION_LABEL_CLASS}>
              {isSquad
                ? t(($) => $.preview.squad_instructions_label)
                : t(($) => $.preview.agent_instructions_label)}
            </h3>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              aria-expanded={showInstructions}
              onClick={() => setShowInstructions((visible) => !visible)}
            >
              {showInstructions ? t(($) => $.preview.collapse) : t(($) => $.preview.expand)}
            </Button>
          </div>
          {showInstructions ? (
            <RichContent
              content={instructions}
              density="compact"
              className="mt-1.5 max-h-80 overflow-y-auto rounded-lg border border-border p-3"
            />
          ) : null}
        </section>
      ) : null}
    </div>
  );
}
