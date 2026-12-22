import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { TemplateDetail } from "@multica/core/templates";
import { renderWithI18n } from "../../test/i18n";

vi.mock("../../rich-content", () => ({
  RichContent: ({ content, density }: { content: string; density: string }) => (
    <div data-testid="rich-content" data-density={density}>
      {content}
    </div>
  ),
}));

import { TemplatePreview } from "./template-preview";

const SQUAD_TEMPLATE: TemplateDetail = {
  id: "t-squad",
  kind: "squad",
  name: "Delivery",
  description: "Ships the work.",
  source_type: "squad",
  source_id: "sq-1",
  source_name: "Delivery",
  member_count: 3,
  skill_count: 2,
  size_bytes: 9183,
  applied_count: 3,
  created_by: { id: "user-1", name: "Ada" },
  created_at: "2026-12-21T08:30:00Z",
  updated_at: "2026-12-21T08:30:00Z",
  last_applied_at: "2026-12-22T02:11:00Z",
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
        handle: "approver",
        name: "",
        role: "",
        is_leader: false,
        is_human: true,
        instructions: "",
        skill_refs: [],
        secret_fields: [],
      },
    ],
    skills: [
      { name: "engineering-playbook", description: "How we build", source: "bundled" },
      { name: "review-checklist", description: "", source: "url" },
    ],
  },
};

const AGENT_TEMPLATE: TemplateDetail = {
  ...SQUAD_TEMPLATE,
  id: "t-agent",
  kind: "agent",
  name: "Tester",
  description: "",
  source_type: "agent",
  member_count: 1,
  skill_count: 0,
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

describe("TemplatePreview", () => {
  it("describes a squad template's handoff mode, members and skills", () => {
    renderWithI18n(<TemplatePreview template={SQUAD_TEMPLATE} />);

    expect(screen.getByRole("heading", { name: "Description" })).toBeInTheDocument();
    expect(screen.getByText("Ships the work.")).toBeInTheDocument();
    expect(screen.getByText("leader (leader assigns)")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Members (2)" })).toBeInTheDocument();
    expect(screen.getByText("Delivery lead").closest("li")).toHaveTextContent(
      "Delivery leaddelivery-leadSquad LeaderLeader",
    );
    expect(screen.getByText("approver").closest("li")).toHaveTextContent(
      "approverHuman slot",
    );
    expect(screen.getByRole("heading", { name: "Skills (2)" })).toBeInTheDocument();
    expect(screen.getByText("engineering-playbook").closest("li")).toHaveTextContent(
      "How we buildBundled",
    );
    expect(screen.getByText("review-checklist").closest("li")).toHaveTextContent(
      "External URL",
    );
    expect(screen.getByRole("heading", { name: "Squad instructions" })).toBeInTheDocument();
  });

  it("shows a member's name first, followed by its handle and role", () => {
    const [lead] = SQUAD_TEMPLATE.preview.members;
    renderWithI18n(
      <TemplatePreview
        template={{
          ...SQUAD_TEMPLATE,
          preview: {
            ...SQUAD_TEMPLATE.preview,
            members: [{ ...lead!, handle: "agent", name: "交付负责人", role: "研发" }],
          },
        }}
      />,
    );

    expect(screen.getByText("交付负责人").closest("li")).toHaveTextContent(
      "交付负责人agent研发Leader",
    );
  });

  it("shows only the handle for a member that carries no name", () => {
    renderWithI18n(
      <TemplatePreview
        template={{
          ...SQUAD_TEMPLATE,
          preview: {
            ...SQUAD_TEMPLATE.preview,
            members: [{ ...SQUAD_TEMPLATE.preview.members[0]!, name: "" }],
          },
        }}
      />,
    );

    expect(screen.getAllByText("delivery-lead")).toHaveLength(1);
    expect(screen.getByText("delivery-lead").closest("li")).toHaveTextContent(
      "delivery-leadSquad LeaderLeader",
    );
  });

  it("keeps a human slot to its handle and role even when it carries a name", () => {
    const [lead, approver] = SQUAD_TEMPLATE.preview.members;
    renderWithI18n(
      <TemplatePreview
        template={{
          ...SQUAD_TEMPLATE,
          preview: { ...SQUAD_TEMPLATE.preview, members: [lead!, { ...approver!, name: "Ada" }] },
        }}
      />,
    );

    expect(screen.queryByText("Ada")).not.toBeInTheDocument();
    expect(screen.getByText("approver").closest("li")).toHaveTextContent("approverHuman slot");
  });

  it("shows the instructions on request and hides them again", async () => {
    const user = userEvent.setup();
    renderWithI18n(<TemplatePreview template={SQUAD_TEMPLATE} />);

    expect(screen.queryByTestId("rich-content")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Show instructions" }));

    const content = screen.getByTestId("rich-content");
    expect(content).toHaveTextContent("Ship it.");
    expect(content).toHaveAttribute("data-density", "compact");

    await user.click(screen.getByRole("button", { name: "Hide" }));

    expect(screen.queryByTestId("rich-content")).not.toBeInTheDocument();
  });

  it("reduces an agent template to its instructions and shows no empty sections", async () => {
    const user = userEvent.setup();
    renderWithI18n(<TemplatePreview template={AGENT_TEMPLATE} />);

    expect(screen.queryByRole("heading", { name: "Description" })).not.toBeInTheDocument();
    expect(screen.queryByText(/leader assigns|self-assign/)).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: /Members/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: /Skills/ })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Show instructions" }));

    expect(screen.getByRole("heading", { name: "Instructions" })).toBeInTheDocument();
    expect(screen.getByTestId("rich-content")).toHaveTextContent("Test.");
  });
});
