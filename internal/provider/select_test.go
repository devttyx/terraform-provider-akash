package provider

import (
	"strings"
	"testing"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

func bid(provider, amount string) akash.Bid {
	return akash.Bid{
		ID:    akash.LeaseID{Dseq: "123", Provider: provider, Gseq: 1, Oseq: 1},
		State: "open",
		Price: akash.Price{Denom: "uact", Amount: amount},
	}
}

func TestSelectBidFiltersByProviderAddress(t *testing.T) {
	// The requested provider is also the more expensive one, so a passing
	// result cannot be the price sort doing the work.
	bids := []akash.Bid{bid("akash1aaa", "1.000000000000000000"), bid("akash1bbb", "0.500000000000000000")}

	got, err := SelectBid("123", bids, "akash1aaa", "")
	if err != nil {
		t.Fatalf("SelectBid: %v", err)
	}
	if got.ID.Provider != "akash1aaa" {
		t.Errorf("provider = %q, want akash1aaa", got.ID.Provider)
	}
}

func TestSelectBidFiltersByMaxBidPrice(t *testing.T) {
	bids := []akash.Bid{
		bid("akash1aaa", "0.400000000000000000"),
		bid("akash1bbb", "1.500000000000000000"),
	}

	// 1.5 is at the ceiling, so it must be kept; 2.0 is over it.
	got, err := SelectBid("123", bids[1:], "", "1.5uact")
	if err != nil {
		t.Fatalf("SelectBid at ceiling: %v", err)
	}
	if got.ID.Provider != "akash1bbb" {
		t.Errorf("at ceiling: provider = %q, want akash1bbb", got.ID.Provider)
	}

	if _, err := SelectBid("123", []akash.Bid{bid("akash1ccc", "2")}, "", "1.5uact"); err == nil {
		t.Error("over ceiling: want error, got nil")
	}
}

func TestSelectBidNoMatchDiagnostic(t *testing.T) {
	bids := []akash.Bid{bid("akash1aaa", "0.4"), bid("akash1bbb", "0.9"), bid("akash1ccc", "0.9")}

	_, err := SelectBid("1785046161516", bids, "akash1zzz", "0.1uact")
	if err == nil {
		t.Fatal("want no-match error, got nil")
	}
	want := []string{
		"1785046161516", // dseq
		"3 bid",         // bids seen
		"akash1zzz",     // active provider_address filter
		"0.1uact",       // active max_bid_price filter
		"placement",     // checklist: SDL placement constraints
		"max_bid_price", // checklist: price too low
		"offline",       // checklist: provider offline
		"credentials",   // checklist: invalid image credentials
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("diagnostic does not mention %q:\n%s", w, err)
		}
	}
}

func TestSelectBidRejectsDenomMismatch(t *testing.T) {
	// Bids settle in uact; the design doc's "uakt" example is a different
	// denomination and must never be silently converted or silently skipped.
	_, err := SelectBid("123", []akash.Bid{bid("akash1aaa", "0.4")}, "", "10000uakt")
	if err == nil {
		t.Fatal("want denom mismatch error, got nil")
	}
	for _, want := range []string{"uakt", "uact"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

func TestSelectBidTakesCheapest(t *testing.T) {
	bids := []akash.Bid{
		bid("akash1aaa", "1.000000000000000000"),
		bid("akash1bbb", "0.500000000000000000"),
		bid("akash1ccc", "2.000000000000000000"),
	}

	got, err := SelectBid("123", bids, "", "")
	if err != nil {
		t.Fatalf("SelectBid: %v", err)
	}
	if got.ID.Provider != "akash1bbb" {
		t.Errorf("provider = %q, want akash1bbb", got.ID.Provider)
	}
}

func TestSelectBidTieBreaksOnProviderAddress(t *testing.T) {
	// Equal prices written differently, so the tie-break is reached only if the
	// comparison is on value rather than on the amount string.
	bids := []akash.Bid{
		bid("akash1ccc", "0.500000000000000000"),
		bid("akash1aaa", "0.5"),
		bid("akash1bbb", "0.500000000000000000"),
	}

	got, err := SelectBid("123", bids, "", "")
	if err != nil {
		t.Fatalf("SelectBid: %v", err)
	}
	if got.ID.Provider != "akash1aaa" {
		t.Errorf("provider = %q, want akash1aaa", got.ID.Provider)
	}
}
