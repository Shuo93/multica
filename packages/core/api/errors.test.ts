// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError, errorMessage, errorParams } from "./errors";

describe("errorMessage", () => {
  it("returns the error string of a JSON error body", () => {
    const err = new ApiError("template not found", 404, "Not Found", { error: "template not found" });

    expect(errorMessage(err)).toBe("template not found");
  });

  it("returns undefined when the response carries no error string", () => {
    const gateway = new ApiError("API error: 502 Bad Gateway", 502, "Bad Gateway");
    const empty = new ApiError("", 413, "Payload Too Large", { error: "" });

    expect(errorMessage(gateway)).toBeUndefined();
    expect(errorMessage(empty)).toBeUndefined();
    expect(errorMessage(new TypeError("Failed to fetch"))).toBeUndefined();
  });
});

describe("errorParams", () => {
  it("returns the params object of a coded error body", () => {
    const err = new ApiError("Skill exists", 409, "Conflict", {
      error: "Skill exists",
      code: "skill_conflict",
      params: { name: "engineering-playbook" },
    });

    expect(errorParams(err)).toEqual({ name: "engineering-playbook" });
  });

  it("returns undefined when the body carries no params object", () => {
    const uncoded = new ApiError("template not found", 404, "Not Found", { error: "template not found" });
    const listed = new ApiError("Bad request", 400, "Bad Request", { error: "Bad request", params: ["lead"] });

    expect(errorParams(uncoded)).toBeUndefined();
    expect(errorParams(listed)).toBeUndefined();
    expect(errorParams(new TypeError("Failed to fetch"))).toBeUndefined();
  });
});
