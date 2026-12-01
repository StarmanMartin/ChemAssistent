package agent

import (
	"math"
	"strconv"
)

// UsageEntry is one chat completion's cost: model, seconds, input_tokens,
// output_tokens, cached_tokens, reasoning_tokens, cost (nil where the server
// reported none). A JSON object like Python's, so history/evals store it as is.
type UsageEntry = map[string]any

func roundTo(x float64, digits int) float64 {
	f, err := strconv.ParseFloat(strconv.FormatFloat(x, 'f', digits, 64), 64)
	if err != nil {
		return math.Round(x)
	}
	return f
}

func usageField(usage map[string]any, key string) any {
	if n, ok := number(usage[key]); ok {
		return n
	}
	// Python passes any value through; a non-number is rare enough to keep as is.
	return usage[key]
}

// NewUsageEntry is usage_entry: OpenAI's usage fields (prompt_tokens = input,
// completion_tokens = output, which includes reasoning tokens). usage may be nil.
func NewUsageEntry(model string, seconds float64, usage map[string]any) UsageEntry {
	promptDetails := asMap(usage["prompt_tokens_details"])
	completionDetails := asMap(usage["completion_tokens_details"])
	return UsageEntry{"model": model, "seconds": roundTo(seconds, 3),
		"input_tokens": usageField(usage, "prompt_tokens"), "output_tokens": usageField(usage, "completion_tokens"),
		"cached_tokens":    usageField(promptDetails, "cached_tokens"),
		"reasoning_tokens": usageField(completionDetails, "reasoning_tokens"),
		"cost":             usageField(usage, "cost")}
}

// UsageTotal is usage_total: the sum of the entries; a count is nil if no
// request reported it.
func UsageTotal(entries []UsageEntry) map[string]any {
	seconds := 0.0
	for _, e := range entries {
		if n, ok := number(e["seconds"]); ok {
			if i, isInt := n.(int64); isInt {
				seconds += float64(i)
			} else {
				seconds += n.(float64)
			}
		}
	}
	total := map[string]any{"requests": len(entries), "seconds": roundTo(seconds, 3)}
	for _, key := range []string{"input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens", "cost"} {
		var ints int64
		var floats float64
		isFloat, found := false, false
		for _, e := range entries {
			n, ok := number(e[key])
			if !ok {
				continue
			}
			found = true
			switch x := n.(type) {
			case int64:
				ints += x
				floats += float64(x)
			case float64:
				isFloat = true
				floats += x
			}
		}
		switch {
		case !found:
			total[key] = nil
		case isFloat && key == "cost":
			total[key] = roundTo(floats, 6)
		case isFloat:
			total[key] = floats
		default:
			total[key] = ints
		}
	}
	return total
}
