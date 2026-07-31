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
	bids := []akash.Bid{bid("akash1aaa", "1.000000000000000000"), bid("akash1bbb", "0.500000000000000000")}

	got, err := SelectBid("123", bids, "akash1aaa", "", nil)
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

	got, err := SelectBid("123", bids[1:], "", "1.5uact", nil)
	if err != nil {
		t.Fatalf("SelectBid at ceiling: %v", err)
	}
	if got.ID.Provider != "akash1bbb" {
		t.Errorf("at ceiling: provider = %q, want akash1bbb", got.ID.Provider)
	}

	if _, err := SelectBid("123", []akash.Bid{bid("akash1ccc", "2")}, "", "1.5uact", nil); err == nil {
		t.Error("over ceiling: want error, got nil")
	}
}

func TestSelectBidNoMatchDiagnostic(t *testing.T) {
	bids := []akash.Bid{bid("akash1aaa", "0.4"), bid("akash1bbb", "0.9"), bid("akash1ccc", "0.9")}

	_, err := SelectBid("1785046161516", bids, "akash1zzz", "0.1uact", nil)
	if err == nil {
		t.Fatal("want no-match error, got nil")
	}
	want := []string{
		"1785046161516",
		"3 bid",
		"akash1zzz",
		"0.1uact",
		"placement",
		"max_bid_price",
		"offline",
		"credentials",
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("diagnostic does not mention %q:\n%s", w, err)
		}
	}
}

func TestSelectBidRejectsDenomMismatch(t *testing.T) {
	_, err := SelectBid("123", []akash.Bid{bid("akash1aaa", "0.4")}, "", "10000uakt", nil)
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

	got, err := SelectBid("123", bids, "", "", nil)
	if err != nil {
		t.Fatalf("SelectBid: %v", err)
	}
	if got.ID.Provider != "akash1bbb" {
		t.Errorf("provider = %q, want akash1bbb", got.ID.Provider)
	}
}

func TestSelectBidFiltersByAuditStatus(t *testing.T) {
	bids := []akash.Bid{
		bid("akash1cheap", "0.400000000000000000"),
		bid("akash1audited", "0.900000000000000000"),
	}
	audited := map[string]bool{"akash1audited": true}

	got, err := SelectBid("123", bids, "", "", audited)
	if err != nil {
		t.Fatalf("SelectBid: %v", err)
	}
	if got.ID.Provider != "akash1audited" {
		t.Errorf("provider = %q, want akash1audited even though akash1cheap undercuts it", got.ID.Provider)
	}

	_, err = SelectBid("123", bids[:1], "", "", audited)
	if err == nil {
		t.Fatal("only unaudited bids: want no-match error, got nil")
	}
	if !strings.Contains(err.Error(), "audited_only = true") {
		t.Errorf("diagnostic does not mention the audited_only filter:\n%s", err)
	}
}

func TestSelectBidTieBreaksOnProviderAddress(t *testing.T) {
	bids := []akash.Bid{
		bid("akash1ccc", "0.500000000000000000"),
		bid("akash1aaa", "0.5"),
		bid("akash1bbb", "0.500000000000000000"),
	}

	got, err := SelectBid("123", bids, "", "", nil)
	if err != nil {
		t.Fatalf("SelectBid: %v", err)
	}
	if got.ID.Provider != "akash1aaa" {
		t.Errorf("provider = %q, want akash1aaa", got.ID.Provider)
	}
}
