package driveworkspace

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

const testWinFspTarget = `\Device\Volume{7746d188-f89f-4ee3-b970-942236e7dd63}\`

// Build a mount-point REPARSE_DATA_BUFFER like WinFsp's FspMountSet_Directory.
func junctionData(target, display string) []byte {
	substitute := utf16.Encode([]rune(target))
	printName := utf16.Encode([]rune(display))
	data := binary.LittleEndian.AppendUint32(nil, 0xa0000003)
	for _, field := range []uint16{
		uint16(12 + 2*(len(substitute)+len(printName))), 0,
		0, uint16(2 * len(substitute)), uint16(2*len(substitute) + 2), uint16(2 * len(printName)),
	} {
		data = binary.LittleEndian.AppendUint16(data, field)
	}
	for _, name := range [][]uint16{substitute, printName} {
		for _, ch := range name {
			data = binary.LittleEndian.AppendUint16(data, ch)
		}
		data = binary.LittleEndian.AppendUint16(data, 0)
	}
	return data
}

func TestWinFspJunction(t *testing.T) {
	valid := junctionData(testWinFspTarget, testWinFspTarget)
	if winFspVolume(valid) != testWinFspTarget {
		t.Fatal("rejected a WinFsp volume junction")
	}
	for _, target := range []string{
		`\??\C:\missing`,
		strings.Replace(testWinFspTarget, `\Device\`, `\??\`, 1),
		strings.Replace(testWinFspTarget, "7746", "xxxx", 1),
		strings.TrimSuffix(testWinFspTarget, `\`),
		testWinFspTarget + "folder",
	} {
		if winFspVolume(junctionData(target, target)) != "" {
			t.Errorf("accepted target %q", target)
		}
	}
	if winFspVolume(junctionData(testWinFspTarget, strings.ToUpper(testWinFspTarget))) != "" {
		t.Error("accepted a different display name")
	}
	for i := range valid {
		if winFspVolume(valid[:i]) != "" {
			t.Fatalf("accepted truncated junction at %d", i)
		}
	}
	for _, i := range []int{0, 4, 6, 8, 10, 12, 14, len(valid) - 1} {
		data := append([]byte(nil), valid...)
		data[i] ^= 1
		if winFspVolume(data) != "" {
			t.Errorf("accepted invalid junction byte %d", i)
		}
	}
}
