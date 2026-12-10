package im

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"csgclaw/internal/identity"
)

var fileReferenceLiteralPattern = regexp.MustCompile(`@"(?:[^"\\]|\\.)*"`)
var mentionHandleStart = regexp.MustCompile(fileReferenceLiteralPattern.String() + "|@")

func isMentionWordRune(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.N) || r == '.' || r == '_' || r == '-'
}

// visitMentionHandles picks the longest complete known name after each @.
// Spaces and punctuation can belong to a name or to the surrounding message.
func visitMentionHandles(content string, lookup func(string) string, visit func(start, end int, userID string)) {
	lastEnd := 0
	for _, loc := range mentionHandleStart.FindAllStringIndex(content, -1) {
		start, nameStart := loc[0], loc[1]
		if start < lastEnd || nameStart-start != 1 {
			continue
		}
		previous, _ := utf8.DecodeLastRuneInString(content[:start])
		if isMentionWordRune(previous) {
			continue
		}
		end, userID := matchMentionHandle(content[nameStart:], lookup)
		if userID != "" {
			lastEnd = nameStart + end
			visit(start, lastEnd, userID)
		}
	}
}

func matchMentionHandle(text string, lookup func(string) string) (end int, userID string) {
	plainEnd := len(text)
	for offset, r := range text {
		if !isMentionWordRune(r) {
			plainEnd = offset
			break
		}
	}
	if plainEnd > 0 {
		if id := lookup(strings.ToLower(text[:plainEnd])); id != "" {
			end, userID = plainEnd, id
		}
	}
	count := utf8.RuneCountInString(text[:plainEnd])
	for offset, r := range text[plainEnd:] {
		if count == identity.MaxMentionNameRunes || strings.ContainsRune("@<>\"/\\", r) || unicode.IsControl(r) {
			break
		}
		count++
		offset += plainEnd
		_, size := utf8.DecodeRuneInString(text[offset:])
		after := offset + size
		next, _ := utf8.DecodeRuneInString(text[after:])
		if !isMentionWordRune(next) && !unicode.IsSpace(r) {
			if id := lookup(strings.ToLower(text[:after])); id != "" {
				end, userID = after, id
			}
		}
	}
	return end, userID
}
