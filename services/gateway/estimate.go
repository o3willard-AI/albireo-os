package main

// Token estimation for the reservation the specification requires: "Before a
// request is sent, the LLM gateway reserves its maximum possible size, so one
// large request cannot overshoot the limit."
//
// This estimate is deliberately pessimistic. Dividing bytes by three instead of
// the usual four characters per token over-counts English, and counting each
// message's role wrapper as a fixed overhead keeps the estimate above the
// provider's own figure for the shapes this gateway sends. The provider's
// reported usage always replaces the estimate after the response; the estimate
// exists only to hold budget while the request is in flight.

const (
	bytesPerTokenEstimate = 3
	messageOverheadTokens = 4
	replyOverheadTokens   = 3
)

// EstimatePromptTokens over-counts the prompt on purpose.
func EstimatePromptTokens(roles, contents []string) int64 {
	total := int64(replyOverheadTokens)
	for index, content := range contents {
		total += int64(len(content))/bytesPerTokenEstimate + 1
		if index < len(roles) {
			total += int64(len(roles[index]))/bytesPerTokenEstimate + messageOverheadTokens
		} else {
			total += messageOverheadTokens
		}
	}
	return total
}

// ReservationTokens is the maximum the whole exchange may consume: the
// pessimistic prompt estimate plus the largest reply the caller allowed.
func ReservationTokens(prompt, maxOutputTokens int64) int64 {
	if maxOutputTokens < 0 {
		maxOutputTokens = 0
	}
	return prompt + maxOutputTokens
}
