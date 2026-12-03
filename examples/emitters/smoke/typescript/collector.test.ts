import { expect, it } from "vitest";
import { scope } from "../../typescript/tract";

it("records evidence from a Vitest test", () => {
  scope("emitter.smoke", emit => {
    emit("emitter.done", { ok: true });
    emit("emitter.empty", {});
  });
  expect(true).toBe(true);
});
