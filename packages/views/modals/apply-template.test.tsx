import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { TemplateDetail, TemplateSummary } from "@multica/core/templates";
import { ApiError } from "@multica/core/api/errors";
import enTemplates from "../locales/en/templates.json";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";

const mocks = vi.hoisted(() => ({
  templates: [] as TemplateSummary[],
  details: {} as Record<string, TemplateDetail>,
  detailError: false,
  runtimes: [] as Array<{
    id: string;
    name: string;
    status: string;
    provider?: string;
    owner_id: string | null;
    visibility: string;
  }>,
  runtimesPending: false,
  listError: false,
  applyTemplate: vi.fn(),
  saving: false,
  invalidateTemplates: vi.fn(),
  invalidateTemplateTargets: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[] }) => {
    const key = options.queryKey ?? [];
    if (key[0] === "templates") {
      return key[1] === "detail"
        ? {
            data: mocks.detailError ? undefined : mocks.details[key[2] as string],
            isPending: false,
            isError: mocks.detailError,
          }
        : {
            data: mocks.templates,
            isPending: false,
            isError: mocks.listError,
          };
    }
    if (key[0] === "runtimes") {
      return { data: mocks.runtimes, isPending: mocks.runtimesPending };
    }
    return { data: [], isPending: false, isError: false };
  },
  useQueryClient: () => ({}),
  useMutation: (options: {
    mutationFn: (variables: unknown) => Promise<unknown>;
    onSuccess?: (data: unknown, variables: unknown) => void;
    onError?: (error: unknown, variables: unknown) => void;
  }) => ({
    get isPending() {
      return mocks.saving;
    },
    mutate: (variables: unknown) => {
      mocks.saving = true;
      void Promise.resolve(options.mutationFn(variables)).then(
        (data) => {
          mocks.saving = false;
          options.onSuccess?.(data, variables);
        },
        (error) => {
          mocks.saving = false;
          options.onError?.(error, variables);
        },
      );
    },
  }),
}));
vi.mock("@multica/core/templates", () => ({
  templateListOptions: () => ({ queryKey: ["templates"] }),
  templateDetailOptions: (_wsId: string, id: string) => ({
    queryKey: ["templates", "detail", id],
  }),
  invalidateTemplates: mocks.invalidateTemplates,
  invalidateTemplateTargets: mocks.invalidateTemplateTargets,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ userId: "user-1", role: "member", member: null, isLoading: false }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
}));
vi.mock("@multica/core/runtimes", () => ({
  isRuntimeUsableForUser: (
    runtime: { owner_id: string | null; visibility: string },
    userId: string | null,
  ) => runtime.owner_id === userId || runtime.visibility === "public",
  runtimeDisplayName: (runtime: { name: string }) => runtime.name,
  runtimeListOptions: () => ({ queryKey: ["runtimes"] }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/acme/agents/${id}`,
    squadDetail: (id: string) => `/acme/squads/${id}`,
    runtimes: () => "/acme/runtimes",
  }),
}));
vi.mock("@multica/core/api", async () => {
  const { ApiError: Refusal, errorMessage, errorParams } = await import(
    "@multica/core/api/errors"
  );
  return {
    ApiError: Refusal,
    api: { applyTemplate: mocks.applyTemplate },
    errorCode: (err: unknown) =>
      err instanceof Refusal ? (err.body as { code?: string } | undefined)?.code : undefined,
    errorMessage,
    errorParams,
    clientErrorMessage: (err: { message?: string; status: number }) =>
      err.status >= 400 && err.status < 500 ? err.message : undefined,
  };
});
vi.mock("../agents/components/runtime-picker", async () => {
  const React = await import("react");
  return {
    RuntimePicker: ({
      label,
      runtimes,
      runtimesLoading,
      selectedRuntimeId,
      onSelect,
    }: {
      label?: string;
      runtimes: Array<{ id: string; name: string }>;
      runtimesLoading: boolean;
      selectedRuntimeId: string;
      onSelect: (id: string) => void;
    }) => {
      React.useEffect(() => {
        if (selectedRuntimeId === "" && runtimes[0]) onSelect(runtimes[0].id);
      }, [selectedRuntimeId, runtimes, onSelect]);
      return (
        <select
          aria-label={label}
          value={selectedRuntimeId}
          disabled={runtimesLoading}
          onChange={(event) => onSelect(event.target.value)}
        >
          {runtimes.map((runtime) => (
            <option key={runtime.id} value={runtime.id}>
              {runtime.name}
            </option>
          ))}
        </select>
      );
    },
  };
});
vi.mock("../agents/components/model-dropdown", () => ({
  ModelDropdown: ({
    label,
    value,
    onChange,
    disabled,
  }: {
    label?: string;
    value: string;
    onChange: (value: string) => void;
    disabled?: boolean;
  }) => (
    <input
      aria-label={label}
      value={value}
      disabled={disabled}
      onChange={(event) => onChange(event.target.value)}
    />
  ),
}));
vi.mock("../templates/components/template-preview", () => ({
  TemplatePreview: ({ template }: { template: TemplateDetail }) => (
    <div data-testid="template-preview">{template.name}</div>
  ),
}));

import { ApplyTemplateModal, applyFailure } from "./apply-template";

const SQUAD_TEMPLATE: TemplateSummary = {
  id: "t-squad",
  kind: "squad",
  name: "Delivery",
  description: "Ships the work.",
  source_type: "squad",
  source_id: "sq-1",
  source_name: "Delivery",
  member_count: 2,
  skill_count: 1,
  size_bytes: 9183,
  applied_count: 3,
  created_by: { id: "user-1", name: "Ada" },
  created_at: "2026-12-21T08:30:00Z",
  updated_at: "2026-12-21T08:30:00Z",
  last_applied_at: "2026-12-22T02:11:00Z",
};

const AGENT_TEMPLATE: TemplateSummary = {
  ...SQUAD_TEMPLATE,
  id: "t-agent",
  kind: "agent",
  name: "Tester",
  source_type: "file",
  source_id: null,
  source_name: null,
  member_count: 1,
  skill_count: 0,
};

const SQUAD_DETAIL: TemplateDetail = {
  ...SQUAD_TEMPLATE,
  preview: {
    handoff_mode: "leader",
    instructions: "Ship it.",
    members: [
      {
        handle: "delivery-lead",
        name: "Delivery lead",
        role: "Squad Leader",
        is_leader: true,
        is_human: false,
        instructions: "Lead.",
        skill_refs: [],
        secret_fields: [],
      },
      {
        handle: "delivery-engineer",
        name: "Delivery engineer",
        role: "Principal Engineer",
        is_leader: false,
        is_human: false,
        instructions: "Build.",
        skill_refs: [],
        secret_fields: [],
      },
      {
        handle: "approver",
        name: "",
        role: "Decision Maker",
        is_leader: false,
        is_human: true,
        instructions: "",
        skill_refs: [],
        secret_fields: [],
      },
    ],
    skills: [{ name: "engineering-playbook", description: "", source: "bundled" }],
  },
};

const AGENT_DETAIL: TemplateDetail = {
  ...AGENT_TEMPLATE,
  preview: {
    handoff_mode: "direct",
    instructions: "",
    members: [
      {
        handle: "tester",
        name: "Tester",
        role: "Principal Engineer",
        is_leader: true,
        is_human: false,
        instructions: "Test.",
        skill_refs: [],
        secret_fields: [],
      },
    ],
    skills: [],
  },
};

const REVIEW_TEMPLATE: TemplateSummary = {
  ...SQUAD_TEMPLATE,
  id: "t-review",
  name: "Review Crew",
  source_id: "sq-9",
  source_name: "Review Crew",
};

const REVIEW_DETAIL: TemplateDetail = {
  ...REVIEW_TEMPLATE,
  preview: {
    handoff_mode: "direct",
    instructions: "Review it.",
    members: [
      {
        handle: "reviewer",
        name: "Reviewer",
        role: "Principal Reviewer",
        is_leader: true,
        is_human: false,
        instructions: "Review.",
        skill_refs: [],
        secret_fields: [],
      },
    ],
    skills: [],
  },
};

const RUNTIMES = [
  { id: "rt-mine", name: "My Mac", status: "online", owner_id: "user-1", visibility: "private" },
  { id: "rt-off", name: "Offline Mac", status: "offline", owner_id: "user-1", visibility: "private" },
  { id: "rt-other", name: "Private box", status: "online", owner_id: "user-2", visibility: "private" },
  { id: "rt-public", name: "Shared box", status: "online", owner_id: "user-2", visibility: "public" },
];

const APPLIED = {
  kind: "squad",
  squad: { id: "sq-2", name: "Delivery" },
  agents: [
    { handle: "delivery-lead", id: "a-lead", name: "Delivery lead" },
    { handle: "delivery-engineer", id: "a-dev", name: "Delivery engineer" },
  ],
  skills: [{ name: "engineering-playbook", status: "reused" }],
  notices: [
    {
      code: "human_slot_skipped",
      message: "The human slot was not created.",
      params: { handle: "approver", role: "Decision Maker" },
    },
  ],
};

function refusal(message: string, status: number, body?: unknown) {
  return new ApiError(message, status, String(status), body);
}

function adapter(): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/agents",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
}

function renderWizard(data?: Record<string, unknown> | null) {
  const onClose = vi.fn();
  const navigation = adapter();
  renderWithI18n(
    <NavigationProvider value={navigation}>
      <ApplyTemplateModal onClose={onClose} data={data} />
    </NavigationProvider>,
  );
  return { onClose, push: navigation.push };
}

async function reachRuntimeStep(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("option", { name: /Delivery/ }));
  await user.click(screen.getByRole("button", { name: "Next" }));
  await user.click(screen.getByRole("button", { name: "Next" }));
  await screen.findByRole("combobox", { name: "Default runtime" });
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.templates = [SQUAD_TEMPLATE, AGENT_TEMPLATE];
  mocks.details = { "t-squad": SQUAD_DETAIL, "t-agent": AGENT_DETAIL };
  mocks.detailError = false;
  mocks.runtimes = RUNTIMES;
  mocks.runtimesPending = false;
  mocks.listError = false;
  mocks.saving = false;
});

describe("ApplyTemplateModal step 1", () => {
  it("lists only the kind it was opened with and lets the user switch kind", async () => {
    const user = userEvent.setup();
    renderWizard({ kind: "agent" });

    const list = screen.getByRole("listbox", { name: "Choose template" });
    expect(await within(list).findByRole("option", { name: /Tester/ })).toBeInTheDocument();
    expect(within(list).queryByRole("option", { name: /Delivery/ })).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Agents/ })).toHaveAttribute("aria-selected", "true");

    await user.click(screen.getByRole("tab", { name: /All/ }));

    expect(within(list).getByRole("option", { name: /Delivery/ })).toBeInTheDocument();
  });

  it("searches templates by name and says when nothing matches", async () => {
    const user = userEvent.setup();
    renderWizard();

    await user.type(screen.getByRole("searchbox", { name: "Search templates" }), "del");

    const list = screen.getByRole("listbox", { name: "Choose template" });
    expect(within(list).getByRole("option", { name: /Delivery/ })).toBeInTheDocument();
    expect(within(list).queryByRole("option", { name: /Tester/ })).not.toBeInTheDocument();

    await user.type(screen.getByRole("searchbox", { name: "Search templates" }), "ivery-x");

    expect(within(list).getByText("No matching templates")).toBeInTheDocument();
  });

  it("moves the selection with the arrow keys and confirms it with Enter", async () => {
    renderWizard();
    const list = screen.getByRole("listbox", { name: "Choose template" });
    await within(list).findByRole("option", { name: /Delivery/ });

    fireEvent.keyDown(list, { key: "ArrowDown" });
    expect(within(list).getByRole("option", { name: /Delivery/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByTestId("template-preview")).toHaveTextContent("Delivery");

    fireEvent.keyDown(list, { key: "ArrowDown" });
    expect(within(list).getByRole("option", { name: /Tester/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    fireEvent.keyDown(list, { key: "Enter" });

    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("Tester");
  });

  it("keeps Next disabled until a template is chosen", async () => {
    renderWizard();

    await screen.findByRole("option", { name: /Delivery/ });

    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();
  });

  it("reports a list that could not be loaded instead of showing it as empty", async () => {
    mocks.listError = true;
    renderWizard();

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load templates");
    expect(screen.queryByText("No matching templates")).not.toBeInTheDocument();
  });

  it("reports contents that could not be loaded and keeps Next disabled", async () => {
    const user = userEvent.setup();
    mocks.detailError = true;
    renderWizard();

    await user.click(await screen.findByRole("option", { name: /Delivery/ }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Failed to load template contents",
    );
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();
  });

  it("keeps a typed name when the selection returns to the same template", async () => {
    const user = userEvent.setup();
    renderWizard({ templateId: "t-squad" });

    await user.clear(screen.getByRole("textbox", { name: "Name" }));
    await user.type(screen.getByRole("textbox", { name: "Name" }), "Platform team");
    await user.click(screen.getByRole("button", { name: "Back" }));
    const list = screen.getByRole("listbox", { name: "Choose template" });
    await within(list).findByRole("option", { name: /Delivery/ });

    fireEvent.keyDown(list, { key: "ArrowUp" });
    fireEvent.keyDown(list, { key: "Enter" });

    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("Platform team");
  });
});

describe("ApplyTemplateModal apply", () => {
  it("creates a squad from a template with the first usable runtime", async () => {
    const user = userEvent.setup();
    mocks.applyTemplate.mockResolvedValue(APPLIED);
    const { onClose, push } = renderWizard({ kind: "squad" });

    await reachRuntimeStep(user);
    const runtime = screen.getByRole("combobox", { name: "Default runtime" });
    expect([...runtime.querySelectorAll("option")].map((option) => option.textContent)).toEqual([
      "My Mac",
      "Shared box",
    ]);

    await user.click(screen.getByRole("button", { name: "Create" }));

    expect(mocks.applyTemplate).toHaveBeenCalledWith("t-squad", {
      name: "Delivery",
      runtime_id: "rt-mine",
      skill_conflict: "reuse",
      agent_name_conflict: "rename",
    });
    expect(mocks.invalidateTemplateTargets).toHaveBeenCalledTimes(1);
    expect(mocks.invalidateTemplates).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("heading", { name: "Created" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Delivery" })).toHaveAttribute(
      "href",
      "/acme/squads/sq-2",
    );
    expect(screen.getByRole("link", { name: "Delivery engineer" })).toHaveAttribute(
      "href",
      "/acme/agents/a-dev",
    );
    expect(screen.getByText("engineering-playbook").closest("li")).toHaveTextContent("Reused");
    expect(
      screen.getByText(
        'The human slot "approver" (Decision Maker) was not created: applying a template creates agents only.',
      ),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Open squad" }));

    expect(onClose).toHaveBeenCalledTimes(1);
    expect(push).toHaveBeenCalledWith("/acme/squads/sq-2");
  });

  it("leaves Qoder Cloud runtimes out of the default and the member pickers", async () => {
    const user = userEvent.setup();
    mocks.runtimes = [
      {
        id: "rt-qoder",
        name: "Qoder Cloud Agents",
        status: "online",
        provider: "qoder_cloud",
        owner_id: "user-1",
        visibility: "private",
      },
      RUNTIMES[0]!,
    ];
    renderWizard({ templateId: "t-squad" });

    await user.click(screen.getByRole("button", { name: "Next" }));
    const runtime = await screen.findByRole("combobox", { name: "Default runtime" });
    expect([...runtime.querySelectorAll("option")].map((option) => option.textContent)).toEqual([
      "My Mac",
    ]);
    expect(runtime).toHaveValue("rt-mine");

    await user.click(
      screen.getByRole("checkbox", { name: "Override runtimes for individual members" }),
    );
    await user.click(screen.getAllByRole("button", { name: "Use default runtime" })[0]!);

    expect(await screen.findByRole("button", { name: "My Mac" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Qoder Cloud Agents" })).not.toBeInTheDocument();
  });

  it("closes from Done without leaving the page", async () => {
    const user = userEvent.setup();
    mocks.applyTemplate.mockResolvedValue(APPLIED);
    const { onClose, push } = renderWizard({ templateId: "t-squad" });

    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Create" }));
    await user.click(await screen.findByRole("button", { name: "Done" }));

    expect(onClose).toHaveBeenCalledTimes(1);
    expect(push).not.toHaveBeenCalled();
  });

  it("shows the server's sentence for a notice that carries no params", async () => {
    const user = userEvent.setup();
    mocks.applyTemplate.mockResolvedValue({
      ...APPLIED,
      notices: [
        {
          code: "leader_defaulted",
          message: "The first agent member leads the new squad.",
          params: {},
        },
      ],
    });
    renderWizard({ templateId: "t-squad" });

    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Create" }));

    expect(
      await screen.findByText("The first agent member leads the new squad."),
    ).toBeInTheDocument();
  });

  it("sends the model and the member overrides that were set", async () => {
    const user = userEvent.setup();
    mocks.applyTemplate.mockResolvedValue(APPLIED);
    renderWizard({ templateId: "t-squad" });

    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByRole("combobox", { name: "Default runtime" });
    await user.type(screen.getByRole("textbox", { name: "Default model (optional)" }), "glm-4.7");
    await user.click(
      screen.getByRole("checkbox", { name: "Override runtimes for individual members" }),
    );

    const overrides = screen.getAllByRole("button", { name: "Use default runtime" });
    expect(overrides).toHaveLength(2);
    await user.click(overrides[1]!);
    await user.click(await screen.findByRole("button", { name: "Shared box" }));

    await user.click(screen.getByRole("button", { name: "Create" }));

    expect(mocks.applyTemplate).toHaveBeenCalledWith("t-squad", {
      name: "Delivery",
      runtime_id: "rt-mine",
      model: "glm-4.7",
      bindings: [{ handle: "delivery-engineer", runtime_id: "rt-public" }],
      skill_conflict: "reuse",
      agent_name_conflict: "rename",
    });
  });

  it("offers no member override for an agent template and opens the created agent", async () => {
    const user = userEvent.setup();
    mocks.applyTemplate.mockResolvedValue({
      kind: "agent",
      squad: null,
      agents: [{ handle: "tester", id: "a-test", name: "Tester" }],
      skills: [],
      notices: [],
    });
    const { push } = renderWizard({ kind: "agent" });

    await user.click(await screen.findByRole("option", { name: /Tester/ }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByRole("combobox", { name: "Default runtime" });
    expect(
      screen.queryByRole("checkbox", { name: "Override runtimes for individual members" }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Create" }));

    expect(mocks.applyTemplate).toHaveBeenCalledWith("t-agent", {
      name: "Tester",
      runtime_id: "rt-mine",
      skill_conflict: "reuse",
      agent_name_conflict: "rename",
    });
    await user.click(await screen.findByRole("button", { name: "Open agent" }));

    expect(push).toHaveBeenCalledWith("/acme/agents/a-test");
  });

  it("sends the typed name without its surrounding spaces", async () => {
    const user = userEvent.setup();
    mocks.applyTemplate.mockResolvedValue(APPLIED);
    renderWizard({ templateId: "t-squad" });

    const name = screen.getByRole("textbox", { name: "Name" });
    await user.clear(name);
    await user.type(name, "  Platform team  ");
    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByRole("combobox", { name: "Default runtime" });

    await user.click(screen.getByRole("button", { name: "Create" }));

    expect(mocks.applyTemplate).toHaveBeenCalledWith("t-squad", {
      name: "Platform team",
      runtime_id: "rt-mine",
      skill_conflict: "reuse",
      agent_name_conflict: "rename",
    });
  });

  it("starts at the review step for a given template and returns to the list", async () => {
    const user = userEvent.setup();
    renderWizard({ templateId: "t-squad" });

    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("Delivery");

    await user.click(screen.getByRole("button", { name: "Back" }));

    const list = screen.getByRole("listbox", { name: "Choose template" });
    expect(await within(list).findByRole("option", { name: /Delivery/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("keeps Next on the review step disabled while the name is empty", async () => {
    const user = userEvent.setup();
    renderWizard({ templateId: "t-squad" });
    const name = screen.getByRole("textbox", { name: "Name" });

    await user.clear(name);

    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();

    await user.type(name, "Platform team");

    expect(screen.getByRole("button", { name: "Next" })).not.toBeDisabled();
  });

  it("reports contents that could not be loaded on the review step", async () => {
    mocks.detailError = true;
    renderWizard({ templateId: "t-squad" });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Failed to load template contents",
    );
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();
  });

  it("leaves the previous template's member overrides out of the request", async () => {
    const user = userEvent.setup();
    mocks.templates = [SQUAD_TEMPLATE, REVIEW_TEMPLATE];
    mocks.details = { "t-squad": SQUAD_DETAIL, "t-review": REVIEW_DETAIL };
    mocks.applyTemplate.mockResolvedValue({
      ...APPLIED,
      squad: { id: "sq-3", name: "Review Crew" },
    });
    renderWizard({ templateId: "t-squad" });

    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByRole("combobox", { name: "Default runtime" });
    await user.click(
      screen.getByRole("checkbox", { name: "Override runtimes for individual members" }),
    );
    const overrides = screen.getAllByRole("button", { name: "Use default runtime" });
    await user.click(overrides[1]!);
    await user.click(await screen.findByRole("button", { name: "Shared box" }));

    await user.click(screen.getByRole("button", { name: "Back" }));
    await user.click(screen.getByRole("button", { name: "Back" }));
    await user.click(screen.getByRole("option", { name: /Review Crew/ }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("Review Crew");
    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByRole("combobox", { name: "Default runtime" });
    expect(
      screen.getByRole("checkbox", { name: "Override runtimes for individual members" }),
    ).not.toBeChecked();

    await user.click(screen.getByRole("button", { name: "Create" }));

    expect(mocks.applyTemplate).toHaveBeenCalledWith("t-review", {
      name: "Review Crew",
      runtime_id: "rt-mine",
      skill_conflict: "reuse",
      agent_name_conflict: "rename",
    });
  });
});

describe("ApplyTemplateModal errors", () => {
  async function refuse(error: Error) {
    const user = userEvent.setup();
    mocks.applyTemplate.mockRejectedValue(error);
    renderWizard({ templateId: "t-squad" });
    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByRole("combobox", { name: "Default runtime" });
    await user.click(screen.getByRole("button", { name: "Create" }));
    return screen.findByRole("alert");
  }

  it("returns to the review step and names the skill when a skill conflicts", async () => {
    const alert = await refuse(
      refusal("engineering-playbook already exists", 409, {
        error: "engineering-playbook already exists",
        code: "skill_conflict",
        params: { name: "engineering-playbook" },
      }),
    );

    expect(alert).toHaveTextContent(
      'Skill "engineering-playbook" conflicts with an existing workspace skill.',
    );
    expect(screen.getByRole("textbox", { name: "Name" })).toBeInTheDocument();
  });

  it("stays on the runtime step and names the member whose runtime is not usable", async () => {
    const alert = await refuse(
      refusal("delivery-engineer: private runtime", 403, {
        error: "delivery-engineer: private runtime",
        code: "runtime_not_usable",
        params: { handle: "delivery-engineer", name: "Delivery engineer" },
      }),
    );

    expect(alert).toHaveTextContent(
      'The runtime assigned to "Delivery engineer" ("delivery-engineer") is not usable. Pick another one.',
    );
    expect(screen.getByRole("combobox", { name: "Default runtime" })).toBeInTheDocument();
  });

  it("lists the members without a runtime and stays on the runtime step", async () => {
    const alert = await refuse(
      refusal("members without runtime", 400, {
        error: "members without runtime",
        code: "runtime_required",
        params: {
          handles: ["delivery-lead", "delivery-engineer"],
          names: ["Delivery lead", "Delivery engineer"],
        },
      }),
    );

    expect(alert).toHaveTextContent(
      'These members have no usable runtime: "Delivery lead", "Delivery engineer" ("delivery-lead", "delivery-engineer"). Pick runtimes for them and retry.',
    );
    expect(screen.getByRole("combobox", { name: "Default runtime" })).toBeInTheDocument();
  });

  it("names the member by handle alone when the response carries no name", async () => {
    const alert = await refuse(
      refusal("delivery-engineer: private runtime", 403, {
        error: "delivery-engineer: private runtime",
        code: "runtime_not_usable",
        params: { handle: "delivery-engineer" },
      }),
    );

    expect(alert).toHaveTextContent(
      'The runtime assigned to "delivery-engineer" is not usable. Pick another one.',
    );
  });

  it("shows the server's sentence when a coded response carries no params", async () => {
    const alert = await refuse(
      refusal("members without runtime: delivery-lead", 400, {
        error: "members without runtime: delivery-lead",
        code: "runtime_required",
      }),
    );

    expect(alert).toHaveTextContent("members without runtime: delivery-lead");
  });

  it("shows the generic sentence when a coded response carries neither params nor a sentence", async () => {
    const alert = await refuse(refusal("Bad Request", 400, { code: "runtime_required" }));

    expect(alert).toHaveTextContent("Failed to apply template");
  });

  it("returns to the list and refreshes it when the template is gone", async () => {
    const alert = await refuse(
      refusal("template not found", 404, { error: "template not found" }),
    );

    expect(alert).toHaveTextContent("template not found");
    expect(screen.getByRole("listbox", { name: "Choose template" })).toBeInTheDocument();
    expect(mocks.invalidateTemplates).toHaveBeenCalledTimes(1);
  });

  it("names the limits when the server gives no reason for a size refusal", async () => {
    const alert = await refuse(refusal("API error: 413 Request Entity Too Large", 413));

    expect(alert).toHaveTextContent(
      "The template exceeds the limits (50 agents, 100 skills, 500 files).",
    );
    expect(screen.getByRole("textbox", { name: "Name" })).toBeInTheDocument();
  });

  it("shows the server's reason when a referenced skill cannot be fetched", async () => {
    const reason = "https://example.com/skills/demo: upstream unavailable";
    const alert = await refuse(refusal(reason, 503, { error: reason }));

    expect(alert).toHaveTextContent(reason);
    expect(screen.getByRole("textbox", { name: "Name" })).toBeInTheDocument();
  });

  it("shows the generic reason when a gateway answers without a JSON body", async () => {
    const alert = await refuse(refusal("API error: 502 Bad Gateway", 502));

    expect(alert).toHaveTextContent("Failed to apply template");
    expect(screen.getByRole("textbox", { name: "Name" })).toBeInTheDocument();
  });

  it("shows a generic reason for a server failure and lets the user retry", async () => {
    const alert = await refuse(refusal("db down", 500));

    expect(alert).toHaveTextContent("Failed to apply template");
    expect(screen.getByRole("button", { name: "Create" })).not.toBeDisabled();
  });

  it("clears the banner when the user steps back", async () => {
    await refuse(refusal("db down", 500));

    await userEvent.setup().click(screen.getByRole("button", { name: "Back" }));

    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});

describe("ApplyTemplateModal without a usable runtime", () => {
  it("points at the runtimes page instead of offering a picker", async () => {
    const user = userEvent.setup();
    mocks.runtimes = [RUNTIMES[1]!, RUNTIMES[2]!];
    const { onClose, push } = renderWizard({ templateId: "t-squad" });

    await user.click(screen.getByRole("button", { name: "Next" }));

    expect(screen.getByText("No usable and online runtimes right now")).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Default runtime" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Open runtimes" }));

    expect(onClose).toHaveBeenCalledTimes(1);
    expect(push).toHaveBeenCalledWith("/acme/runtimes");
  });
});

describe("ApplyTemplateModal while creating", () => {
  it("locks the dialog until the server answers", async () => {
    const user = userEvent.setup();
    let finish: (value: unknown) => void = () => {};
    mocks.applyTemplate.mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const onClose = vi.fn();
    function Harness() {
      const [, redraw] = useState(0);
      return (
        <>
          <button type="button" data-testid="redraw" onClick={() => redraw((count) => count + 1)}>
            redraw
          </button>
          <ApplyTemplateModal onClose={onClose} data={{ templateId: "t-squad" }} />
        </>
      );
    }
    renderWithI18n(
      <NavigationProvider value={adapter()}>
        <Harness />
      </NavigationProvider>,
    );

    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByRole("combobox", { name: "Default runtime" });
    await user.click(screen.getByRole("button", { name: "Create" }));
    await user.click(screen.getByTestId("redraw"));

    expect(screen.getByRole("button", { name: "Creating..." })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Back" })).toBeDisabled();
    for (const button of screen.getAllByRole("button", { name: "Cancel" })) {
      expect(button).toBeDisabled();
    }
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(onClose).not.toHaveBeenCalled();

    await act(async () => {
      finish(APPLIED);
    });

    expect(await screen.findByRole("heading", { name: "Created" })).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
  });
});

describe("applyFailure", () => {
  const t = ((
    select: (root: typeof enTemplates) => string,
    params?: Record<string, string>,
  ) =>
    Object.entries(params ?? {}).reduce(
      (text, [key, value]) => text.replaceAll(`{{${key}}}`, value),
      select(enTemplates),
    )) as never;
  const limitText = "The template exceeds the limits (50 agents, 100 skills, 500 files).";
  const generic = "Failed to apply template";
  const cases = [
    [
      refusal("members without runtime", 400, {
        error: "members without runtime",
        code: "runtime_required",
        params: {
          handles: ["delivery-lead", "delivery-engineer"],
          names: ["Delivery lead", "Delivery engineer"],
        },
      }),
      3,
      'These members have no usable runtime: "Delivery lead", "Delivery engineer" ("delivery-lead", "delivery-engineer"). Pick runtimes for them and retry.',
    ],
    [
      refusal("lead: private", 403, {
        error: "lead: private",
        code: "runtime_not_usable",
        params: { handle: "delivery-lead", name: "Delivery lead" },
      }),
      3,
      'The runtime assigned to "Delivery lead" ("delivery-lead") is not usable. Pick another one.',
    ],
    [
      refusal("engineering-playbook already exists", 409, {
        error: "engineering-playbook already exists",
        code: "skill_conflict",
        params: { name: "engineering-playbook" },
      }),
      2,
      'Skill "engineering-playbook" conflicts with an existing workspace skill.',
    ],
    [
      refusal("Delivery", 409, {
        error: "Delivery",
        code: "agent_name_conflict",
        params: { name: "Delivery" },
      }),
      2,
      'Name "Delivery" conflicts with an existing agent.',
    ],
    [
      refusal("members without runtime: delivery-lead", 400, {
        error: "members without runtime: delivery-lead",
        code: "runtime_required",
      }),
      3,
      "members without runtime: delivery-lead",
    ],
    [refusal("Bad Request", 400, { code: "skill_conflict" }), 2, generic],
    [
      refusal("unknown handle", 400, {
        error: "unknown handle",
        code: "template_invalid",
        params: { handle: "ghost" },
      }),
      1,
      "The template contents could not be parsed. Choose a template again.",
    ],
    [refusal("template not found", 404, { error: "template not found" }), 1, "template not found"],
    [refusal("Not Found", 404), 1, "Template not found. Choose a template again."],
    [
      refusal("template has 60 agents", 413, { error: "template has 60 agents" }),
      2,
      "template has 60 agents",
    ],
    [refusal("API error: 413 Request Entity Too Large", 413), 2, limitText],
    [
      refusal("referenced skill rejected: bad input", 422, {
        error: "referenced skill rejected: bad input",
      }),
      2,
      "referenced skill rejected: bad input",
    ],
    [refusal("Unprocessable Content", 422), 2, generic],
    [
      refusal("registry unreachable", 503, { error: "registry unreachable" }),
      2,
      "registry unreachable",
    ],
    [
      refusal("bad gateway", 502, { error: "bad gateway" }),
      2,
      "bad gateway",
    ],
    [
      refusal("gateway timeout", 504, { error: "gateway timeout" }),
      2,
      "gateway timeout",
    ],
    [refusal("API error: 502 Bad Gateway", 502), 2, generic],
    [refusal("agent limit reached", 400, { error: "agent limit reached" }), 3, "agent limit reached"],
    [refusal("db down", 500), 3, generic],
    [refusal("db down", 500, { error: "pq: deadlock detected" }), 3, generic],
    [new TypeError("Failed to fetch"), 3, generic],
  ] as const;

  it.each(cases)("maps refusal %# to the step that can fix it", (error, step, text) => {
    expect(applyFailure(error, t)).toEqual({ step, text });
  });
});
