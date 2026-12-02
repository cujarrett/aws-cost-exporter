package main

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

func point(ts string, usd float64) types.Datapoint {
	t, _ := time.Parse(time.RFC3339, ts)
	return types.Datapoint{Timestamp: aws.Time(t), Maximum: aws.Float64(usd)}
}

func TestMonthlyBills(t *testing.T) {
	points := []types.Datapoint{
		point("2026-10-30T00:00:00Z", 0.70),
		point("2026-10-31T00:00:00Z", 0.72),
		// The estimate resets when a new month starts.
		point("2026-11-01T00:00:00Z", 0.02),
		point("2026-11-29T00:00:00Z", 1.59),
		point("2026-11-15T00:00:00Z", 0.90),
		{Timestamp: nil, Maximum: aws.Float64(99)},
	}

	got := monthlyBills(points)

	want := map[string]float64{"2026-10": 0.72, "2026-11": 1.59}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for month, usd := range want {
		if got[month] != usd {
			t.Errorf("%s: got %v, want %v", month, got[month], usd)
		}
	}
}
