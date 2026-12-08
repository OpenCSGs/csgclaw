// Mirrors Scion's web routes. The MCP path for a personal repository omits "user/".
const reserved = new Set([
  "src",
  "login",
  "search",
  "settings",
  "profile",
  "users",
  "orgs",
  "admin",
  "assets",
  "hub",
  "ci",
  "mcp",
  "oauth",
  ".well-known",
]);
export function scionURL(repository: string) {
  const parts = repository.split("/");
  if (parts[0] === "user" && parts.length >= 3) parts.shift();
  const prefix = reserved.has(parts[0]) ? "/src/" : "/";
  return "https://scion.opencsg.com" + prefix + parts.map(encodeURIComponent).join("/");
}
