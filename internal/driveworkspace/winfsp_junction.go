package driveworkspace

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"

	"github.com/google/uuid"
)

// WinFsp's FspMountSet_Directory stores the same NUL-terminated NT volume
// name twice. Require that exact layout before considering a junction stale.
func winFspVolume(data []byte) string {
	const (
		mountPointTag = 0xa0000003 // IO_REPARSE_TAG_MOUNT_POINT
		prefix        = `\Device\Volume`
		nameLen       = len(prefix) + len(`{00000000-0000-0000-0000-000000000000}\`)
	)
	var point struct {
		Tag                        uint32
		Length, Reserved           uint16
		TargetOffset, TargetLength uint16
		PrintOffset, PrintLength   uint16
		Target, Print              [nameLen + 1]uint16
	}
	n, err := binary.Decode(data, binary.LittleEndian, &point)
	if err != nil || n != len(data) || point.Tag != mountPointTag || int(point.Length) != n-8 || point.Reserved != 0 ||
		point.TargetOffset != 0 || int(point.TargetLength) != nameLen*2 ||
		int(point.PrintOffset) != (nameLen+1)*2 || point.PrintLength != point.TargetLength ||
		point.Target != point.Print || point.Target[nameLen] != 0 {
		return ""
	}
	name := string(utf16.Decode(point.Target[:nameLen]))
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, `\`) ||
		uuid.Validate(name[len(prefix):len(name)-1]) != nil {
		return ""
	}
	return name
}
