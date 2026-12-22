import { expect, it } from "vitest";
import { streamTextDecoder } from "@/shared/realtime/streamText";

it("only appends to the matching room and sequence and recovers with a full snapshot", () => {
  const decode = streamTextDecoder();
  const msg = (room_id: string, content: string, text_sequence?: number, text_base?: number) =>
    decode({ type: "message.created", room_id, message: { id: "a", content }, text_sequence, text_base });
  expect(msg("1", "中文", 1)?.message?.content).toBe("中文");
  expect(msg("2", "x", 2, 1)?.type).toBe("connection.open");
  expect(msg("2", "y", 3, 2)).toBeNull();
  expect(msg("1", "🙂", 4, 1)?.message?.content).toBe("中文🙂");
  decode({ type: "connection.open" });
  expect(msg("1", "suffix", 5, 4)?.type).toBe("connection.open");
  expect(msg("1", "final")?.message?.content).toBe("final");
  expect(msg("1", "unexpected", 6, 5)?.type).toBe("connection.open");
});
