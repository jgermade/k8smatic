import { describe, expect, test } from "vite-plus/test";
import { ApiError } from "./api";
import { problemsOf } from "./stack";

describe("stack page", () => {
  test("reads the problems of a refused save", () => {
    const err = new ApiError(422, "the stack is not valid", { problems: ["a", 2, "b"] });
    expect(problemsOf(err)).toEqual(["a", "b"]);
    expect(problemsOf(new ApiError(409, "conflict", { problems: ["a"] }))).toEqual([]);
    expect(problemsOf(new Error("x"))).toEqual([]);
  });
});
