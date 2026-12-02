package ir

import (
	"testing"
	"time"
)

func TestClientIRRoundTrip(t *testing.T) {
	assertJSONRoundTrip(t, ClientIR{
		BaseURL:      "https://api.example.com/v1",
		UserAgent:    "terraform-provider-example/1.0.0",
		RetryMax:     intPtr(3),
		RetryWaitMin: 100 * time.Millisecond,
		RetryWaitMax: 5 * time.Second,
		Timeout:      durationPtr(30 * time.Second),
		Pagination: &PaginationIR{
			Style:            "cursor",
			CursorField:      "next_cursor",
			TotalCountHeader: "X-Total-Count",
			NextLinkHeader:   "Link",
		},
	})
}
