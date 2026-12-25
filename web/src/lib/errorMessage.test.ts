import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { errorMessage } from "./errorMessage";

describe("errorMessage", () => {
  it("returns an ApiError's message without its name", () => {
    expect(errorMessage(new ApiError(409, "already trashed"))).toBe("already trashed");
  });

  it("returns a plain Error's message", () => {
    expect(errorMessage(new Error("disk full"))).toBe("disk full");
  });

  it("returns a string as is", () => {
    expect(errorMessage("boom")).toBe("boom");
  });

  it("stringifies undefined", () => {
    expect(errorMessage(undefined)).toBe("undefined");
  });
});
