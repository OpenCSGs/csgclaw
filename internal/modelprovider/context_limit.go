package modelprovider

import (
	"regexp"
	"strconv"
)

// vLLM reports its effective window in validation messages, often with a
// numeric HTTP code. Check the counts before replacing a generic error.
var (
	inputLimit  = regexp.MustCompile(`^this model's maximum context length is ([0-9]+) tokens\. however, your request has ([0-9]+) input tokens\.`)
	outputLimit = regexp.MustCompile(`^'max_tokens' or 'max_completion_tokens' is too large: ([0-9]+)\. this model's maximum context length is ([0-9]+) tokens and your request has ([0-9]+) input tokens\b`)
)

func vllmContextExceeded(code any, message string) bool {
	switch code {
	case nil, "", "invalid_request_error", "400", float64(400):
	default:
		return false
	}
	if m := inputLimit.FindStringSubmatch(message); m != nil {
		limit, limitErr := strconv.ParseUint(m[1], 10, 64)
		input, inputErr := strconv.ParseUint(m[2], 10, 64)
		// A generation request must have room for at least one output token.
		return limitErr == nil && inputErr == nil && limit > 0 && input >= limit
	}
	if m := outputLimit.FindStringSubmatch(message); m != nil {
		output, outputErr := strconv.ParseUint(m[1], 10, 64)
		limit, limitErr := strconv.ParseUint(m[2], 10, 64)
		input, inputErr := strconv.ParseUint(m[3], 10, 64)
		return outputErr == nil && limitErr == nil && inputErr == nil &&
			input < limit && output > limit-input
	}
	return false
}
