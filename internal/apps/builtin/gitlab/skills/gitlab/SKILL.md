---
name: gitlab
description: Use the GitLab connector to find, read, or update GitLab issues, merge requests, repository files, and pipelines. Use when a task names a GitLab project or link, or requires discovering an operation and its parameters through the connector.
---

# Use the GitLab connector

1. Match the target GitLab host and project to the connector instance described in the Agent's MCP tools. When multiple instances could match, resolve which one owns the project before acting. The connector supplies its configured credentials and API address.
2. If the tool catalog already contains a suitable operation, call that tool with its declared arguments. Otherwise use the search and call tools for the same GitLab instance. Use the actual tool names from the Agent's catalog, which are specific to the installation.
3. Search with an operation name or focused keywords, for example `{"query":"get_issue"}`. Search matches all keywords against the name and description and returns up to eight brief results. With the exact upstream name, call the search tool with `{"name":"get_issue"}` and read the returned `inputSchema` from the JSON text result. If the operation is missing, check the connector instance, configured toolsets, and Agent access.
4. Call the execution tool with `{"name":"<upstream operation name>","arguments":{...}}`. Use the exact upstream name returned by search and preserve the field names and types in its schema. Pass `"arguments":{}` for an operation with no parameters. For a directly exposed tool, pass the operation arguments at the top level.

## Map links to parameters

- For `group/subgroup/project/-/issues/42`, use `group/subgroup/project` as the project path and `42` as the project-local Issue IID. Preserve the full namespace. For the bundled Python MCP, an example execution payload is `{"name":"get_issue","arguments":{"project_id":"group/subgroup/project","issue_iid":"42"}}`.
- For `group/project/-/merge_requests/17`, use the project path and MR IID `17`. Search for `get_merge_request` if the tool is deferred, then use its schema for the IID key and type. Use an Issue or MR IID when the schema asks for an IID.
- For `group/project/-/pipelines/981`, use the project path and pipeline ID `981`. Search for `get_pipeline`; use a pipeline listing with a branch or ref filter when the user asks for the latest pipeline rather than a specific run.

Read the operation result before drawing conclusions. When asked to change GitLab state, confirm the target project and object from the supplied link or a lookup, and perform only the requested change.
