import { expect, it } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { relayIdentity } from "./relayAuthor";

const t = createTranslator("en");
it("uses a remote label only for relay messages and ignores malformed fields", () => {
  expect(relayIdentity({ content: "", metadata: { relay_account: "local" } }, t)).toBeNull();
  expect(
    relayIdentity(
      {
        content: "",
        metadata: { relay_origin: true, relay_account: "  ", relay_device: 42, relay_account_name: "unverified" },
      },
      t,
    )?.name,
  ).toBe("Remote device");
});
it("falls back to the account when the nickname is empty", () => {
  expect(
    relayIdentity(
      {
        content: "",
        metadata: { relay_origin: true, relay_account: " alice ", relay_account_name: " ", relay_device: "PC" },
      },
      t,
    ),
  ).toMatchObject({ name: "alice", source: "From PC" });
});
