import { describe, expect, it } from "vitest";
import { lessonReach } from "./lessons";

describe("lessonReach", () => {
  it("names the scope a lesson applies to", () => {
    expect(lessonReach("org")).toBe("the whole organization");
    expect(lessonReach("unit/payments/platform")).toBe("unit payments/platform");
    expect(lessonReach("project/shop")).toBe("project shop");
  });
});
