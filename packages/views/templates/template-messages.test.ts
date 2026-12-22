// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TemplateNotice } from "@multica/core/templates";
import enTemplates from "../locales/en/templates.json";
import zhTemplates from "../locales/zh-Hans/templates.json";
import { codedErrorText, noticeText } from "./template-messages";

function makeT(pack: unknown) {
  return ((
    select: (root: typeof enTemplates) => string,
    params?: Record<string, unknown>,
  ) =>
    Object.entries(params ?? {}).reduce(
      (text, [key, value]) => text.replaceAll(`{{${key}}}`, String(value)),
      select(pack as never),
    )) as never;
}

const t = makeT(enTemplates);

const notices: Array<[string, Record<string, unknown>, string]> = [
  [
    "member_inaccessible",
    { count: 2 },
    "Squad members left out of the template because you don't have access to them: 2.",
  ],
  [
    "member_archived",
    { handles: ["old-bot", "reviewer"], names: ["Old Bot", "Review"] },
    'Archived squad members that are not the leader were left out of the template: "Old Bot", "Review" ("old-bot", "reviewer").',
  ],
  [
    "skill_restricted",
    { count: 1 },
    "Skills left out of the template because you don't have access to them: 1.",
  ],
  [
    "secrets_excluded",
    {
      handle: "delivery-lead",
      name: "Delivery lead",
      fields: ["custom_env", "mcp_config"],
    },
    'The source agent "Delivery lead" ("delivery-lead") had "custom_env", "mcp_config" configured. These settings are not part of the template and must be provided again after it is applied.',
  ],
  [
    "human_slot_skipped",
    { handle: "approver", role: "Decision Maker" },
    'The human slot "approver" (Decision Maker) was not created: applying a template creates agents only.',
  ],
  [
    "agent_renamed",
    { from: "Delivery engineer", to: "Delivery engineer-2" },
    'The agent "Delivery engineer" was created as "Delivery engineer-2" because an agent with that name already exists in this workspace.',
  ],
  [
    "skill_reused",
    { name: "engineering-playbook" },
    'The existing skill "engineering-playbook" was reused instead of creating the template\'s skill of the same name.',
  ],
  [
    "skill_renamed",
    { from: "skill-creator", to: "skill-creator-2" },
    'The skill "skill-creator" was created as "skill-creator-2" because a skill with that name already exists in this workspace.',
  ],
  [
    "secret_fields_absent",
    { handle: "delivery-lead", name: "Delivery lead", fields: ["custom_env"] },
    'The agent created for the template member "Delivery lead" ("delivery-lead") is missing "custom_env". The template does not carry these settings, so provide them before using the agent.',
  ],
  [
    "leader_defaulted",
    { handle: "delivery-engineer", name: "Delivery engineer" },
    'No agent member is marked as the leader, so the first agent member "Delivery engineer" ("delivery-engineer") leads the new squad.',
  ],
];

describe("noticeText", () => {
  it.each(notices)("builds the %s sentence from params", (code, params, expected) => {
    const notice: TemplateNotice = { code, message: "server sentence", params };

    expect(noticeText(notice, t)).toBe(expected);
  });

  it.each([
    [
      "secrets_excluded",
      { handle: "delivery-lead", fields: ["custom_env"] },
      'The source agent "delivery-lead" had "custom_env" configured. These settings are not part of the template and must be provided again after it is applied.',
    ],
    [
      "secret_fields_absent",
      { handle: "delivery-lead", name: "", fields: ["custom_env"] },
      'The agent created for the template member "delivery-lead" is missing "custom_env". The template does not carry these settings, so provide them before using the agent.',
    ],
    [
      "leader_defaulted",
      { handle: "delivery-engineer" },
      'No agent member is marked as the leader, so the first agent member "delivery-engineer" leads the new squad.',
    ],
  ])("names the member by handle alone when the %s params carry no name", (code, params, expected) => {
    const notice: TemplateNotice = { code, message: "server sentence", params };

    expect(noticeText(notice, t)).toBe(expected);
  });

  it("writes the member name before the handle with Chinese punctuation", () => {
    const notice: TemplateNotice = {
      code: "secrets_excluded",
      message: "server sentence",
      params: { handle: "delivery-lead", name: "交付负责人", fields: ["custom_env", "mcp_config"] },
    };

    expect(noticeText(notice, makeT(zhTemplates))).toBe(
      '来源智能体"交付负责人"（"delivery-lead"）配置了"custom_env"、"mcp_config"；这些设置不进入模板，应用模板后需要重新提供。',
    );
  });

  it.each([
    ["skill_reused", {}],
    ["member_archived", { handles: ["old-bot"] }],
    ["member_archived", { handles: ["old-bot", 7], names: ["Old Bot", "Other"] }],
    ["member_inaccessible", { count: "2" }],
    ["leader_defaulted", { handle: "" }],
    ["a_code_from_a_newer_server", { handle: "delivery-lead" }],
  ])("shows the server's sentence when the %s params are incomplete", (code, params) => {
    const notice: TemplateNotice = {
      code,
      message: "The server's own sentence.",
      params,
    };

    expect(noticeText(notice, t)).toBe("The server's own sentence.");
  });
});

describe("codedErrorText", () => {
  type Code = Parameters<typeof codedErrorText>[0];
  const complete: Array<[Code, Record<string, unknown>, string]> = [
    [
      "runtime_required",
      {
        handles: ["delivery-lead", "delivery-engineer"],
        names: ["Delivery lead", "Delivery engineer"],
      },
      'These members have no usable runtime: "Delivery lead", "Delivery engineer" ("delivery-lead", "delivery-engineer"). Pick runtimes for them and retry.',
    ],
    [
      "runtime_not_usable",
      { handle: "delivery-engineer", name: "Delivery engineer" },
      'The runtime assigned to "Delivery engineer" ("delivery-engineer") is not usable. Pick another one.',
    ],
    [
      "skill_conflict",
      { name: "engineering-playbook" },
      'Skill "engineering-playbook" conflicts with an existing workspace skill.',
    ],
    ["agent_name_conflict", { name: "Delivery" }, 'Name "Delivery" conflicts with an existing agent.'],
  ];

  it.each(complete)("builds the %s sentence from params", (code, params, expected) => {
    expect(codedErrorText(code, params, t)).toBe(expected);
  });

  const byHandle: Array<[Code, Record<string, unknown>, string]> = [
    [
      "runtime_required",
      { handles: ["delivery-lead", "delivery-engineer"] },
      'These members have no usable runtime: "delivery-lead", "delivery-engineer". Pick runtimes for them and retry.',
    ],
    [
      "runtime_required",
      { handles: ["delivery-lead", "delivery-engineer"], names: ["Delivery lead"] },
      'These members have no usable runtime: "delivery-lead", "delivery-engineer". Pick runtimes for them and retry.',
    ],
    [
      "runtime_not_usable",
      { handle: "delivery-engineer" },
      'The runtime assigned to "delivery-engineer" is not usable. Pick another one.',
    ],
  ];

  it.each(byHandle)("names the members by handle alone when the %s params carry no name", (code, params, expected) => {
    expect(codedErrorText(code, params, t)).toBe(expected);
  });

  const incomplete: Array<[Code, Record<string, unknown> | undefined]> = [
    ["runtime_required", undefined],
    ["runtime_required", { handles: [] }],
    ["runtime_not_usable", { handle: 7 }],
    ["skill_conflict", {}],
    ["agent_name_conflict", { name: "" }],
  ];

  it.each(incomplete)("returns undefined for %s without usable params", (code, params) => {
    expect(codedErrorText(code, params, t)).toBeUndefined();
  });
});
