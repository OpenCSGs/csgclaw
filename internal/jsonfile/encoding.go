package jsonfile

import "bytes"

// TrimUTF8BOM skips an optional byte order mark at the start of a JSON file.
func TrimUTF8BOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\ufeff"))
}
