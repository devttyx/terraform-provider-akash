package provider

import (
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

type priced struct {
	bid   akash.Bid
	price *big.Rat
}

func parsePrice(s string) (*big.Rat, string, error) {
	split := strings.IndexFunc(s, func(r rune) bool { return !unicode.IsDigit(r) && r != '.' })
	if split <= 0 {
		return nil, "", fmt.Errorf("max_bid_price %q must be an amount followed by a denom, e.g. \"1.5uact\"", s)
	}
	amount, ok := new(big.Rat).SetString(s[:split])
	if !ok {
		return nil, "", fmt.Errorf("max_bid_price %q has an unparseable amount %q", s, s[:split])
	}
	return amount, s[split:], nil
}

func noMatchError(dseq string, seen int, providerAddress, maxBidPrice string, auditedOnly bool) error {
	filters := "none"
	if providerAddress != "" || maxBidPrice != "" || auditedOnly {
		var set []string
		if providerAddress != "" {
			set = append(set, "provider_address = "+strconv.Quote(providerAddress))
		}
		if maxBidPrice != "" {
			set = append(set, "max_bid_price = "+strconv.Quote(maxBidPrice))
		}
		if auditedOnly {
			set = append(set, "audited_only = true")
		}
		filters = strings.Join(set, ", ")
	}

	return fmt.Errorf(`no bid matched for deployment %s: %d bid(s) received, active filters: %s
Check:
  - the SDL's placement constraints match what providers advertise
  - max_bid_price is not below what any provider will accept (bids are denominated in uact)
  - the target providers have capacity and are online — an offline provider never bids
  - the image is public, or its registry credentials in the SDL are valid`,
		dseq, seen, filters)
}

// SelectBid picks the cheapest bid that passes the filters. audited is the set
// of audited provider addresses; nil means audit status is not enforced.
func SelectBid(dseq string, bids []akash.Bid, providerAddress, maxBidPrice string, audited map[string]bool) (akash.Bid, error) {
	var ceiling *big.Rat
	var ceilingDenom string
	if maxBidPrice != "" {
		var err error
		if ceiling, ceilingDenom, err = parsePrice(maxBidPrice); err != nil {
			return akash.Bid{}, err
		}
	}

	kept := make([]priced, 0, len(bids))
	for _, b := range bids {
		if providerAddress != "" && b.ID.Provider != providerAddress {
			continue
		}
		if audited != nil && !audited[b.ID.Provider] {
			continue
		}
		price, err := b.Price.Rat()
		if err != nil {
			return akash.Bid{}, err
		}
		if ceiling != nil {
			if b.Price.Denom != ceilingDenom {
				return akash.Bid{}, fmt.Errorf(
					"max_bid_price is denominated in %q but provider %s bid in %q; "+
						"the provider never converts between denominations — restate max_bid_price in %q",
					ceilingDenom, b.ID.Provider, b.Price.Denom, b.Price.Denom)
			}
			if price.Cmp(ceiling) > 0 {
				continue
			}
		}
		kept = append(kept, priced{bid: b, price: price})
	}

	if len(kept) == 0 {
		return akash.Bid{}, noMatchError(dseq, len(bids), providerAddress, maxBidPrice, audited != nil)
	}

	slices.SortStableFunc(kept, func(a, b priced) int {
		if c := a.price.Cmp(b.price); c != 0 {
			return c
		}
		return strings.Compare(a.bid.ID.Provider, b.bid.ID.Provider)
	})
	return kept[0].bid, nil
}
