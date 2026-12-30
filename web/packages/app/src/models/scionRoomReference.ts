import type { ScionIssue } from "@/api/scionRooms";
import type { ComposerSegment } from "./composer";
import { scionURL } from "./scion";

export type ScionFileTarget = { path: string; revision: string; branch: string };
export type RoomTarget = { issue: ScionIssue } | ScionFileTarget;
export function roomReference(
  repository: string,
  target: RoomTarget,
): Extract<ComposerSegment, { type: "scion-reference" }> {
  const base = scionURL(repository);
  if ("issue" in target) {
    const { number, title, kind } = target.issue;
    return {
      type: "scion-reference",
      repository,
      objectType: "issue",
      objectID: String(number),
      label: number + " " + (kind === "epic" ? "Epic · " : "") + title,
      url: base + "/issues/" + number,
    };
  }
  const { path, revision, branch } = target;
  return {
    type: "scion-reference",
    repository,
    objectType: "file",
    objectID: path,
    revision,
    label: path.split("/").at(-1) + " · " + (branch ? branch + "@" : "") + revision.slice(0, 7),
    url: base + "/blob/" + revision + "/" + path.split("/").map(encodeURIComponent).join("/"),
  };
}
export function parseRoomLink(repository: string, href: string) {
  const prefix = scionURL(repository) + "/";
  if (!href.startsWith(prefix) || /[?#]/.test(href)) return;
  const route = href.slice(prefix.length);
  const issue = /^issues\/([1-9]\d*)$/.exec(route);
  if (issue && Number.isSafeInteger(Number(issue[1]))) return { number: Number(issue[1]) };
  const [kind, revision, ...parts] = route.split("/");
  if (kind !== "blob" || !/^[a-f0-9]{40,128}$/.test(revision) || !parts.length) return;
  try {
    const names = parts.map(decodeURIComponent);
    if (names.some((name) => !name || name === "." || name === ".." || /[\\/\r\n\0]/.test(name))) return;
    return { path: names.join("/"), revision };
  } catch {
    return;
  }
}
