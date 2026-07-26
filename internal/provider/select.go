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

// priced pairs a bid with its parsed price so the sort never re-parses and
// never has to swallow a parse error mid-comparison.
type priced struct {
	bid   akash.Bid
	price *big.Rat
}

// parsePrice splits a denominated literal such as "1.5uact" into its exact
// amount and its denom. The denom is compared literally against the bid's own
// denom — the provider never converts between denominations.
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

// noMatchError explains why nothing was selectable. Everything needed to act on
// it is in the message, because the deployment already exists and is billing by
// the time a user reads this.
func noMatchError(dseq string, seen int, providerAddress, maxBidPrice string) error {
	filters := "none"
	if providerAddress != "" || maxBidPrice != "" {
		var set []string
		if providerAddress != "" {
			set = append(set, "provider_address = "+strconv.Quote(providerAddress))
		}
		if maxBidPrice != "" {
			set = append(set, "max_bid_price = "+strconv.Quote(maxBidPrice))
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

// SelectBid picks the bid the deployment should lease. dseq is carried for the
// diagnostic only — an empty bid list has no ID to read it from.
func SelectBid(dseq string, bids []akash.Bid, providerAddress, maxBidPrice string) (akash.Bid, error) {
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
		price, err := b.Price.Rat()
		if err != nil {
			return akash.Bid{}, err
		}
		if ceiling != nil {
			// A mismatch is fatal, never a silent conversion and never a
			// silent skip: quietly dropping every bid would read as "no
			// capacity available" when the real fault is the configured unit.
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
		return akash.Bid{}, noMatchError(dseq, len(bids), providerAddress, maxBidPrice)
	}

	slices.SortStableFunc(kept, func(a, b priced) int {
		if c := a.price.Cmp(b.price); c != 0 {
			return c
		}
		return strings.Compare(a.bid.ID.Provider, b.bid.ID.Provider)
	})
	return kept[0].bid, nil
}
