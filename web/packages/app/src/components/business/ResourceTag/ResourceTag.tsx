import { ConnectorLogo } from "../ConnectorLogo/ConnectorLogo";
import { resourceKey, resourceLabel, type ResourceSnapshot } from "@/models/agentResources";

type ResourceTagProps = {
  resource: ResourceSnapshot;
  removal?: { label: string; disabled?: boolean; onRemove: () => void };
};

export function ResourceTag({ resource, removal }: ResourceTagProps) {
  return (
    <span className="resource-tag" data-resource-type={resource.type} title={resourceKey(resource)}>
      {resource.type === "connector" ? (
        <ConnectorLogo
          name={resourceLabel(resource)}
          identity={resource.connector_id || (resource.source === "mcp" ? resource.id : undefined)}
          className="resource-tag-brand"
          fallback={null}
        />
      ) : null}
      <span className="resource-tag-label">{resourceLabel(resource)}</span>
      {removal ? (
        <button
          type="button"
          className="resource-tag-remove"
          aria-label={`${removal.label} ${resourceLabel(resource)}`}
          disabled={removal.disabled}
          onClick={removal.onRemove}
        />
      ) : null}
    </span>
  );
}
