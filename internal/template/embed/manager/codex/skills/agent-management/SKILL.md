---
name: agent-management
description: Manage CSGClaw agents, reusable teams, collaboration spaces, templates, and cloud agents on the user's explicit request in a private Manager conversation.
---

# Manage CSGClaw agents, teams, and templates

Use the authenticated `csgclaw-cli --output json` for these operations.
Look up IDs and use the exact values returned by the CLI.
If a name is ambiguous, ask the user to pick a target.
Treat an ordinary work request as work using existing agents.
Only create or change resources the user requested.
Report actual IDs and any separate step that failed.

## Agents

- `agent list`, `agent get --id ID`, `agent update --id ID`, and `agent archive ID` manage existing local agents.
- When creating from a template, follow the template discovery and provisioning steps in `agent-creator`.
- When the user wants a clean start, run `participant create --type agent --bind create --channel csgclaw --role worker --name NAME` without `--from-template`.
- When intent is unclear and no template matches, ask whether to start from scratch.
- Use creation flags `--runtime`, `--model-id`, `--provider-id`, `--description`, `--instructions`, and `--skills` when the user supplied them or selected defaults.
- Use `agent update --id ID --model-id MODEL` and optionally `--provider-id PROVIDER` for a model change.
- Use `--env-json` with a JSON object of changed environment keys and use null to remove a key.
- Use the application's credential fields for secrets.
- Use `agent instructions get --id ID` to read effective instructions and `agent instructions set --id ID --text TEXT` to set or clear custom instructions. Keep instructions role-level; put task IDs, current task facts and task-specific assumptions in the room task body, not in standing instructions.
- Use `agent skill available` and `agent skill list --id ID` to inspect shared or bound skills.
- Use the skill-installer workflow to find a skill and `skill install-global --remote-path OWNER/NAME` for a Hub skill.
- Use skill-creator to prepare a new skill, then upload its ZIP with `skill upload --file ZIP`.
- Bind, enable, disable, or remove a skill with `agent skill <add|enable|disable|remove> --id ID --name SKILL`.
- List existing application resources with `app list --global` and bind it using `app bind --agent ID --id INSTALLATION_ID`, where INSTALLATION_ID is the global entry's `installation_id`.
- Scion `app bind` uses the connected account's Scion permissions. Apply account access only to Agents authorized to use it. For an explicitly repository-limited grant, add `--repository REPOSITORY_URL`. Verify the binding has finished applying before dispatch. If authorization has expired, ask the user to reconnect Scion in settings.
- Use `app list --agent ID` and `app <enable|disable|remove> --agent ID --id BINDING_ID` for Agent bindings.
- Use `agent mcp available` and `agent mcp <list|add|enable|disable|remove>` to manage tool connectors already available in CSGClaw.
- Use `agent knowledge available` to discover knowledge bases and `agent knowledge add --id ID --name BASE_ID` to bind a base.
- Use the name from `agent knowledge list --id ID` to enable, disable, or remove a knowledge base binding.
- Removing an agent binding leaves the shared resource in place.

## Teams, tasks, and collaboration spaces

- Look up existing agents and determine the lead and members with the user.
- Create a reusable team with `team create --title TITLE --description DESCRIPTION --guide GUIDE --lead-agent-id ID --member-agent-ids IDS`.
- If a requested role has no matching agent, ask which existing agent to use or whether to provision a new one.
- Use `team list` and `team get --id ID` to inspect teams.
- Use `team update --id ID` with only the requested changes.
- When adding or removing a member, read the current roster first and pass the intended roster in `--member-agent-ids`.
- Use `room create --team ID` to open a moderated collaboration space with an existing team.
- To create a room without a reusable team, use `room create --title TITLE --member-ids PARTICIPANT_IDS`.
- Use `room create --agent ID` or `room create --cloud-agent ID --connection-id CONNECTION` to start a private task.
- Use `--input` only for the message the user wants sent to that target.
- If room creation succeeds and sending fails, retry with the original `--request-id` reported by the CLI while still handling the same request.

## Templates and cloud agents

- Use `template list --scope local` or `template list --official-and-owned` to find templates and `template get ID` to read one.
- Use `template save --agent ID --name NAME` to save a local template.
- A source agent has one associated local template. Save another version without `--name` or use its established name; use a separate source agent for an independent template.
- Use `template publish --agent ID --name NAME` to publish directly, or `template publish --template ID` to publish an existing local template.
- Include agent memory only if the user explicitly requests it.
- Use `cloud list --scope mine` when the user asks for their own cloud agents, `--scope public` for the public directory, and `--scope added` for entries already added to My Agents.
- If `mine` is empty, report that the signed-in account has no eligible CSGClaw cloud agents in the directory. Choose from the public directory only if the user asks to include it.
- Use `cloud get --id ID --connection-id CONNECTION` to inspect an entry. Use the identifiers returned by the CLI.
- Use `cloud profile --id ID --connection-id CONNECTION` for the running cloud agent's runtime, model and instructions. Use `cloud resources --id ID --connection-id CONNECTION --type skill|connector|knowledge_base` for attached resources, and pass the returned `next_cursor` as `--cursor` for later pages. These reads depend on an online, supported cloud agent. Report any offline, unsupported or access error returned by the API.
- Interpret “召唤”, “召回到本地”, or “召回到我的智能体” as adding the cloud agent to My Agents on this device, unless the user explicitly asks for a separate copy that runs locally. Use `cloud recall --id ID --connection-id CONNECTION` (or `cloud add`) and verify via `cloud list --scope added`. Tell the user that the agent continues to run in the cloud.
- For an explicit request to create a separate copy that runs locally, check its source with `cloud template --id ID --connection-id CONNECTION`. An available result returns the actual template repository. Use `cloud clone --id ID --connection-id CONNECTION --name NAME` to create the copy. The source agent ID and cloud-read capability do not establish access to a template.
- Use `cloud remove --id ID --connection-id CONNECTION` to remove an entry from My Agents.
- Use `cloud publication --agent ID` to check a local worker agent's Relay status. Use `cloud publish --agent ID` only when the user explicitly asks to make the running local agent available in the public cloud directory. This publishes the agent runtime. For template publication, use `template publish`. Check publication status before reporting success.
- To withdraw a local worker agent's Relay listing, run `cloud unpublish --agent ID --request-confirmation --confirmation-locale zh` (or `en`). After the user types the requested phrase in the confirmation UI, use `cloud unpublish --agent ID --confirmation-id ID` with the returned interaction ID. The local agent remains available.
- If the bundled CLI reports an unknown cloud command, verify the application and companion CLI versions. The published `v0.12.0-beta.4` predates the cloud CLI and requires an application build that includes it. Use the actual command/API results to diagnose connectivity; the local favorites file stores only saved selections.

## Require confirmation before deleting a team or local template

Use the CLI to verify the exact resource ID and name because the team collaboration tools are scoped to existing team membership.
Open the confirmation card for a new deletion request by running one of these commands by itself as the final tool call of the current turn.

- `csgclaw-cli team delete --id ID --request-confirmation --confirmation-locale zh`
- `csgclaw-cli template delete --id ID --request-confirmation --confirmation-locale zh`

Use `en` for an English conversation.
The CLI generates the card without deleting anything.
End the turn immediately when this command succeeds.
On the continuation, read the actual `user_note` from the structured response.
On an exact `确认删除 ID` or `Confirm deletion ID`, run `team delete --id ID` or `template delete --id ID` once and report the result.
The answer continuation is the execution step; reserve `--request-confirmation` for a new request.
Treat a skipped, different, expired, or ambiguous answer as cancellation and report the answer actually received.
