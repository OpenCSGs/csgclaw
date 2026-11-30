import { expect, it } from "vitest";
import { latestModelRetries, type ModelRetry } from "@/models/turnProgress";

function retry(attempt: number, request_id?: string): ModelRetry {
  return { request_id, attempt, max_attempts: 5, category: "rate_limit", source: "gateway", wait_ms: 3000 };
}

it("keeps the latest attempt per request even when separate retry groups interleave", () => {
  const first = retry(5, "first");
  const second = retry(3, "second");
  expect(latestModelRetries([retry(2, "first"), retry(2, "second"), first, second])).toEqual([first, second]);
});

it("groups an older snapshot by attempt resets", () => {
  const first = retry(5);
  const second = retry(3);
  expect(latestModelRetries([retry(2), retry(3), first, retry(2), second])).toEqual([first, second]);
});
