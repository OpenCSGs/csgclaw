package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Model exchanges repeat large values: tool schemas, instructions, conversation
// history, and response snapshots. Each repeated value is exported once and
// later occurrences point to it, so the bundle stays exact and complete.
const (
	diagnosticRefKey      = "$diagnostic_ref"
	diagnosticRefMinBytes = 256
)

var diagnosticValueReferences = map[string]any{
	"key":         diagnosticRefKey,
	"target":      "rfc6901_json_pointer",
	"min_bytes":   diagnosticRefMinBytes,
	"description": "An object whose only key is " + diagnosticRefKey + " stands for the identical complete value at that JSON Pointer earlier in this document. Captured object keys made of one or more $ followed by diagnostic_ref are written with one extra leading $. Resolve references recursively and remove that extra $ to restore every original value.",
}

// escapeDiagnosticKey keeps captured keys from looking like references; the
// mapping is injective, so resolvers can restore keys by removing one "$".
func escapeDiagnosticKey(key string) string {
	if strings.HasPrefix(key, "$") && strings.TrimLeft(key, "$") == diagnosticRefKey[1:] {
		return "$" + key
	}
	return key
}

type diagnosticEncoder struct {
	seen    map[[sha256.Size]byte]string
	scratch bytes.Buffer
	strings *json.Encoder
}

func newDiagnosticEncoder() *diagnosticEncoder {
	e := &diagnosticEncoder{seen: map[[sha256.Size]byte]string{}}
	e.strings = json.NewEncoder(&e.scratch)
	e.strings.SetEscapeHTML(false)
	return e
}

type diagnosticNode struct {
	kind     byte
	encoded  []byte
	keys     []string
	keyJSON  [][]byte
	children []*diagnosticNode
	size     int
	sum      [sha256.Size]byte
}

// Encode writes raw JSON compactly at the given JSON Pointer location.
func (e *diagnosticEncoder) Encode(out *bytes.Buffer, raw []byte, path string) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return &json.SyntaxError{Offset: decoder.InputOffset()}
	}
	node, err := e.build(value)
	if err != nil {
		return err
	}
	e.emit(out, node, path)
	return nil
}

// Identity is a Merkle hash of the canonical value, so every level is hashed
// once instead of re-serializing each nested subtree.
func (e *diagnosticEncoder) build(value any) (*diagnosticNode, error) {
	hash := sha256.New()
	node := &diagnosticNode{}
	switch v := value.(type) {
	case map[string]any:
		node.kind = 'o'
		node.keys = make([]string, 0, len(v))
		for key := range v {
			node.keys = append(node.keys, key)
		}
		sort.Strings(node.keys)
		hash.Write([]byte{'o'})
		node.size = 2 + max(len(v)-1, 0)
		for i, original := range node.keys {
			key := escapeDiagnosticKey(original)
			node.keys[i] = key
			child, err := e.build(v[original])
			if err != nil {
				return nil, err
			}
			encodedKey, err := e.encodeString(key)
			if err != nil {
				return nil, err
			}
			hash.Write(encodedKey)
			hash.Write(child.sum[:])
			node.size += len(encodedKey) + 1 + child.size
			node.keyJSON = append(node.keyJSON, encodedKey)
			node.children = append(node.children, child)
		}
	case []any:
		node.kind = 'a'
		hash.Write([]byte{'a'})
		node.size = 2 + max(len(v)-1, 0)
		for _, item := range v {
			child, err := e.build(item)
			if err != nil {
				return nil, err
			}
			hash.Write(child.sum[:])
			node.size += child.size
			node.children = append(node.children, child)
		}
	default:
		node.kind = 'l'
		var err error
		switch v := value.(type) {
		case string:
			node.encoded, err = e.encodeString(v)
		case json.Number:
			node.encoded = []byte(v.String())
		case bool:
			node.encoded = strconv.AppendBool(nil, v)
		case nil:
			node.encoded = []byte("null")
		default:
			node.encoded, err = json.Marshal(v)
		}
		if err != nil {
			return nil, err
		}
		hash.Write([]byte{'l'})
		hash.Write(node.encoded)
		node.size = len(node.encoded)
	}
	hash.Sum(node.sum[:0])
	return node, nil
}

func (e *diagnosticEncoder) encodeString(value string) ([]byte, error) {
	e.scratch.Reset()
	if err := e.strings.Encode(value); err != nil {
		return nil, err
	}
	return bytes.Clone(bytes.TrimSuffix(e.scratch.Bytes(), []byte{'\n'})), nil
}

func (e *diagnosticEncoder) emit(out *bytes.Buffer, node *diagnosticNode, path string) {
	if node.size >= diagnosticRefMinBytes {
		if target, ok := e.seen[node.sum]; ok {
			encodedTarget, _ := e.encodeString(target)
			if len(encodedTarget)+len(diagnosticRefKey)+5 < node.size {
				out.WriteString(`{"` + diagnosticRefKey + `":`)
				out.Write(encodedTarget)
				out.WriteByte('}')
				return
			}
		} else {
			e.seen[node.sum] = path
		}
	}
	switch node.kind {
	case 'o':
		out.WriteByte('{')
		for i, key := range node.keys {
			if i > 0 {
				out.WriteByte(',')
			}
			out.Write(node.keyJSON[i])
			out.WriteByte(':')
			e.emit(out, node.children[i], path+"/"+jsonPointerToken(key))
		}
		out.WriteByte('}')
	case 'a':
		out.WriteByte('[')
		for i, child := range node.children {
			if i > 0 {
				out.WriteByte(',')
			}
			e.emit(out, child, path+"/"+strconv.Itoa(i))
		}
		out.WriteByte(']')
	default:
		out.Write(node.encoded)
	}
}

func jsonPointerToken(key string) string {
	return strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
}
