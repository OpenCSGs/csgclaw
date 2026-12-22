package driveworkspace

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestUsageIncludesEmptyFoldersAndRootFiles(t *testing.T) {
	input := `[{"Path":"root.txt","Size":3},{"Path":"one/two/file","Size":7},{"Path":"one/empty","IsDir":true,"Size":-1},{"Path":"one/two","IsDir":true}]`
	s, err := readUsage(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	empty, ok := s.children["one"]["empty"]
	if s.total != 10 || s.children["."]["one"] != 7 || s.children["one"]["two"] != 7 || !ok || empty != 0 {
		t.Fatal(s)
	}
}

func TestUsageDiscardsIncompleteListings(t *testing.T) {
	for _, r := range []io.Reader{
		strings.NewReader(`[{"Path":"x","Size":2},`),
		strings.NewReader(`[{"Path":"x","Size":-1}]`),
		io.MultiReader(strings.NewReader(`[{"Path":"x","Size":2}]`), iotest.ErrReader(io.ErrUnexpectedEOF)),
	} {
		if s, err := readUsage(r); err == nil || s != nil {
			t.Fatal(s, err)
		}
	}
}
