package main

import (
	"strings"
	"testing"
)

func TestTheReservationEstimateOverCountsRatherThanUnderCounts(t *testing.T) {
	// The estimate exists to hold budget while a request is in flight, so being
	// wrong in the safe direction is the whole point. Four characters per token is
	// the usual rule of thumb for English; this estimate must sit above it.
	text := strings.Repeat("the albireo is a twin star system. ", 20)
	estimated := EstimatePromptTokens([]string{"user"}, []string{text})
	if floor := int64(len(text)) / 4; estimated <= floor {
		t.Fatalf("the estimate must exceed four characters per token, got %d for %d bytes", estimated, len(text))
	}
}

func TestNonLatinTextIsNotUnderCounted(t *testing.T) {
	// Three bytes per character is roughly one token per character for CJK text,
	// where the four-characters-per-token rule would badly under-count.
	text := strings.Repeat("漢", 200)
	estimated := EstimatePromptTokens([]string{"user"}, []string{text})
	if estimated < 200 {
		t.Fatalf("200 CJK characters must estimate at least 200 tokens, got %d", estimated)
	}
}

func TestAnEmptyConversationStillReservesSomething(t *testing.T) {
	if estimated := EstimatePromptTokens(nil, nil); estimated <= 0 {
		t.Fatalf("even an empty exchange carries framing, got %d", estimated)
	}
}

func TestTheReservationIncludesTheWholeAllowedReply(t *testing.T) {
	if got := ReservationTokens(100, 500); got != 600 {
		t.Fatalf("the reservation must cover prompt plus reply, got %d", got)
	}
	if got := ReservationTokens(100, -5); got != 100 {
		t.Fatalf("a negative reply allowance must not shrink the reservation, got %d", got)
	}
}
