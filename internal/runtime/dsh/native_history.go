package dsh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"csgclaw/internal/agentengine/contract"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/toolpreview"
	"github.com/klauspost/compress/zstd"
)

var nativeSessionID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

func (r *Runtime) ReadNativeHistory(ctx context.Context, runtimeID string, key contract.ConversationKey, bound string) (contract.NativeHistory, error) {
	root, err := r.rootFor(agentruntime.Handle{RuntimeID: runtimeID})
	if err != nil {
		return contract.NativeHistory{}, err
	}
	if bound == "" {
		meta, err := readMetadata(root)
		if err != nil {
			return contract.NativeHistory{}, err
		}
		bound = meta.Sessions[string(key)]
	}
	if bound == "" {
		return contract.NativeHistory{}, nil
	}
	if !nativeSessionID.MatchString(bound) {
		return contract.NativeHistory{}, errors.New("invalid native DSH session reference")
	}
	sessions := filepath.Join(root, homeDirName, sessionsDirName)
	fsRoot, err := os.OpenRoot(sessions)
	if errors.Is(err, fs.ErrNotExist) {
		return contract.NativeHistory{Session: bound}, nil
	}
	if err != nil {
		return contract.NativeHistory{}, err
	}
	defer fsRoot.Close()
	projects, err := fs.ReadDir(fsRoot.FS(), ".")
	if err != nil {
		return contract.NativeHistory{}, err
	}
	var selected string
	for _, project := range projects {
		if err := ctx.Err(); err != nil {
			return contract.NativeHistory{}, err
		}
		if !project.IsDir() {
			continue
		}
		for _, candidate := range []string{"session.v3.jsonl", "session.v3.jsonl.zstd", "v3.jsonl", "v3.jsonl.zstd"} {
			path := filepath.Join(project.Name(), bound, candidate)
			info, err := fsRoot.Lstat(path)
			if err == nil && info.Mode().IsRegular() {
				if selected != "" {
					return contract.NativeHistory{}, errors.New("ambiguous DSH session log")
				}
				selected = path
			}
		}
	}
	if selected == "" {
		return contract.NativeHistory{Session: bound}, nil
	}
	file, err := fsRoot.Open(selected)
	if err != nil {
		return contract.NativeHistory{}, err
	}
	defer file.Close()
	var input io.Reader = file
	if strings.HasSuffix(selected, ".zstd") {
		reader, err := zstd.NewReader(file, zstd.WithDecoderMaxMemory(64<<20), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return contract.NativeHistory{}, err
		}
		defer reader.Close()
		input = reader
	}
	turns, err := decodeNativeTurns(ctx, input)
	return contract.NativeHistory{Session: bound, Turns: turns}, err
}

type nativeContent struct {
	Type string
	Text string
}
type nativeMessage struct {
	Source  json.RawMessage
	Content json.RawMessage
}

func isDirectDSHUser(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var source struct{ Kind string }
	if json.Unmarshal(raw, &source) == nil {
		return source.Kind == "user"
	}
	var legacy string
	return json.Unmarshal(raw, &legacy) == nil && (legacy == "user" || legacy == "human")
}

func visibleDSHText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []nativeContent
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			out.WriteString(p.Text)
		}
	}
	return out.String()
}

func decodeNativeTurns(ctx context.Context, input io.Reader) ([]contract.NativeTurn, error) {
	reader := bufio.NewScanner(input)
	reader.Buffer(nil, 64<<20)
	// DSH can leave an incomplete final record while flushing a turn.
	// Bound record size without truncating the entire conversation.
	reader.Split(func(data []byte, _ bool) (int, []byte, error) {
		if end := bytes.IndexByte(data, '\n'); end >= 0 {
			return end + 1, data[:end], nil
		}
		return 0, nil, nil
	})
	var turns []contract.NativeTurn
	var current contract.NativeTurn
	calls := make(map[string]int)
	for reader.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var event struct {
			Type string
			Seq  int64
			Data json.RawMessage
		}
		if json.Unmarshal(reader.Bytes(), &event) != nil {
			return nil, errors.New("invalid DSH native history record")
		}
		switch event.Type {
		case "turn/start":
			var turn struct{ Turn int64 }
			if json.Unmarshal(event.Data, &turn) != nil {
				return nil, errors.New("invalid DSH turn")
			}
			clear(calls)
			current = contract.NativeTurn{ID: strconv.FormatInt(turn.Turn, 10)}
		case "user/message":
			var m nativeMessage
			if current.ID != "" && json.Unmarshal(event.Data, &m) == nil && isDirectDSHUser(m.Source) {
				t := visibleDSHText(m.Content)
				if current.Input == "" {
					current.Input = t
				} else if t != "" {
					current.Input += "\n" + t
				}
			}
		case "assistant/message":
			var data struct{ Message nativeMessage }
			if current.ID != "" && json.Unmarshal(event.Data, &data) == nil {
				current.Output += visibleDSHText(data.Message.Content)
			}
		case "tool/call":
			var call struct {
				CallID, Name string
				Arguments    any
			}
			if current.ID == "" || json.Unmarshal(event.Data, &call) != nil || call.CallID == "" {
				continue
			}
			if _, exists := calls[call.CallID]; exists {
				continue
			}
			calls[call.CallID] = len(current.Tools)
			current.Tools = append(current.Tools, toolpreview.Call(call.CallID, call.Name, call.Arguments))
		case "tool/result":
			if current.ID == "" {
				continue
			}
			var result struct {
				Message struct {
					Content []struct {
						Type, ToolCallID string
						IsError          bool
						Content          any
					}
				}
			}
			if json.Unmarshal(event.Data, &result) != nil {
				continue
			}
			for _, part := range result.Message.Content {
				if part.Type != "tool-result" {
					continue
				}
				id := part.ToolCallID
				if id == "" {
					id = strconv.FormatInt(event.Seq, 10)
				}
				i, ok := calls[id]
				if !ok {
					i = len(current.Tools)
					calls[id] = i
					current.Tools = append(current.Tools, contract.NativeTool{ID: id, Kind: "tool_result"})
				}
				t := &current.Tools[i]
				t.Status = "completed"
				if part.IsError {
					t.Status = "failed"
				}
				t.Output = toolpreview.Content(part.Content)
			}
		case "turn/end":
			if current.ID != "" {
				turns = append(turns, current)
				current = contract.NativeTurn{}
			}
		}
	}
	if err := reader.Err(); err != nil {
		return nil, err
	}
	return turns, nil
}
