package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// The validator's raw errors can contain submitted values, including secrets.
// Explain the failure using only the registered schema and field presence.
func platformArgumentError(name string, schema *jsonschema.Schema, args map[string]any) error {
	var missing []string
	for _, key := range schema.Required {
		if _, ok := args[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		hint := ""
		if field := schema.Properties["operation"]; field != nil && slices.Contains(missing, "operation") {
			hint = " Expected " + platformFieldType(field) + "."
			if field.Description != "" {
				hint = " " + field.Description
			}
		}
		return fmt.Errorf("%s: missing required field(s): %s.%s", name, strings.Join(missing, ", "), hint)
	}
	for _, key := range slices.Sorted(maps.Keys(schema.Properties)) {
		value, ok := args[key]
		if !ok {
			continue
		}
		field := schema.Properties[key]
		validator, err := field.Resolve(nil)
		if err != nil || validator.Validate(value) == nil {
			continue
		}
		return fmt.Errorf("%s: invalid %s. Expected %s.", name, key, platformFieldType(field))
	}
	for key := range args {
		if _, ok := schema.Properties[key]; !ok {
			return fmt.Errorf("%s: unexpected field. Use only: %s", name, strings.Join(slices.Sorted(maps.Keys(schema.Properties)), ", "))
		}
	}
	return fmt.Errorf("%s: check the argument types and required fields in the tool schema", name)
}

func platformFieldType(field *jsonschema.Schema) string {
	if len(field.Enum) > 0 {
		values := make([]string, len(field.Enum))
		for i, value := range field.Enum {
			values[i] = fmt.Sprint(value)
		}
		return "one of " + strings.Join(values, ", ")
	}
	kind := field.Type
	if field.Items != nil {
		kind += " of " + platformFieldType(field.Items)
	}
	if field.Minimum != nil {
		kind += fmt.Sprintf(" >= %g", *field.Minimum)
	}
	if field.Maximum != nil {
		kind += fmt.Sprintf(" <= %g", *field.Maximum)
	}
	if field.MinItems != nil {
		kind += fmt.Sprintf(" with at least %d item(s)", *field.MinItems)
	}
	if field.MaxItems != nil {
		kind += fmt.Sprintf(" with at most %d item(s)", *field.MaxItems)
	}
	if field.UniqueItems {
		kind += " with unique items"
	}
	return kind
}
