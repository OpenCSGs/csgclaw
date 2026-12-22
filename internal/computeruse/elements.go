package computeruse

import (
	"regexp"
	"strings"
)

// Keep opaque driver handles private. The public ref is only valid alongside
// this observation's window and frame revision. Never export AX values or URLs.
type Element struct {
	Enabled *bool  `json:"enabled,omitempty"`
	Ref     int    `json:"ref"`
	Role    string `json:"role"`
	Label   string `json:"label,omitempty"`
}

type windowTree struct {
	Revision *uint64 `json:"ui_tree_revision"`
	Snapshot string  `json:"snapshot_id"`
	Elements []struct {
		Token   string `json:"element_token"`
		Role    string `json:"role"`
		Label   string `json:"label"`
		Enabled *bool  `json:"enabled"`
	} `json:"elements"`
}

var elementHandle = regexp.MustCompile(`^s[0-9a-f]{8}:[0-9]+$`)

func (tree windowTree) controls() ([]Element, []string) {
	if tree.Revision == nil || tree.Snapshot == "" {
		return nil, nil
	}
	var controls []Element
	var handles []string
	for _, e := range tree.Elements {
		if !strings.HasPrefix(e.Token, tree.Snapshot+":") || !elementHandle.MatchString(e.Token) {
			continue
		}
		switch strings.TrimPrefix(e.Role, "AX") {
		case "Button", "CheckBox", "RadioButton", "Link", "MenuItem", "PopUpButton", "Tab", "TextField", "ComboBox", "SearchField", "TextArea":
		default:
			continue
		}
		label := []rune(strings.TrimSpace(e.Label))
		if len(label) > 100 {
			label = nil
		} // A truncated label cannot establish an exact match.
		handles = append(handles, e.Token)
		controls = append(controls, Element{e.Enabled, len(handles), e.Role, string(label)})
		if len(controls) == 64 {
			break
		}
	}
	return controls, handles
}
