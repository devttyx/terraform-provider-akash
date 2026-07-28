package akash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// envelope wraps the `data` key every Console API endpoint uses except
// /v1/providers, which returns a bare array.
type envelope[T any] struct {
	Data T `json:"data"`
}

// CreateDeploymentResponse is the result of POST /v1/deployments. dseq is a
// string at data.dseq — the only place it appears (probe finding #1). The
// manifest is passed back to CreateLease verbatim, never re-encoded.
type CreateDeploymentResponse struct {
	Dseq     string `json:"dseq"`
	Manifest string `json:"manifest"`
	SignTx   struct {
		Hash string `json:"hash"`
	} `json:"signTx"`
}

type sdlRequest struct {
	SDL     string   `json:"sdl"`
	Deposit *float64 `json:"deposit,omitempty"` // omitted by Update, which must not restate it
}

// CreateDeployment submits an SDL with a deposit in ACT.
func (c *Client) CreateDeployment(ctx context.Context, sdl string, deposit float64) (*CreateDeploymentResponse, error) {
	body := envelope[sdlRequest]{Data: sdlRequest{SDL: sdl, Deposit: &deposit}}

	var out envelope[CreateDeploymentResponse]
	if err := c.do(ctx, http.MethodPost, "/v1/deployments", body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// LeaseID identifies an order on chain. Bids and leases carry the identical
// tuple, so they share the type.
type LeaseID struct {
	Owner    string `json:"owner"`
	Dseq     string `json:"dseq"`
	Gseq     int    `json:"gseq"`
	Oseq     int    `json:"oseq"`
	Provider string `json:"provider"`
	Bseq     int    `json:"bseq"`
}

// Price is a denominated amount. Bids and leases price in uact (not uakt, and
// not the uakt the SDL quotes — the managed wallet converts). Amount carries 18
// decimals as a string, so it is compared as an exact rational, never a float.
type Price struct {
	Denom  string `json:"denom"`
	Amount string `json:"amount"`
}

// Rat parses Amount exactly. Money comparisons guard a paid resource, so a
// float64 round-trip is not acceptable here.
func (p Price) Rat() (*big.Rat, error) {
	r, ok := new(big.Rat).SetString(p.Amount)
	if !ok {
		return nil, fmt.Errorf("akash: cannot parse price amount %q as a number", p.Amount)
	}
	return r, nil
}

// Bid is one provider's offer on a deployment's order.
type Bid struct {
	ID    LeaseID `json:"id"`
	State string  `json:"state"`
	Price Price   `json:"price"`
}

// ListBids returns every bid on a deployment. The API nests each bid beside an
// escrow account the provider never needs, so only the bid is kept.
func (c *Client) ListBids(ctx context.Context, dseq string) ([]Bid, error) {
	var out envelope[[]struct {
		Bid Bid `json:"bid"`
	}]
	if err := c.do(ctx, http.MethodGet, "/v1/bids?dseq="+url.QueryEscape(dseq), nil, &out); err != nil {
		return nil, err
	}

	bids := make([]Bid, len(out.Data))
	for i, e := range out.Data {
		bids[i] = e.Bid
	}
	return bids, nil
}

// DeploymentStatus is the GET /v1/deployments/{dseq} payload, also returned by
// lease creation and by update.
type DeploymentStatus struct {
	Deployment Deployment `json:"deployment"`
	Leases     []Lease    `json:"leases"`
	Escrow     Escrow     `json:"escrow_account"`
}

// Escrow holds only what the provider reads back: the append-only deposit
// record. The sibling `funds` field is deliberately not decoded — see Deposit.
type Escrow struct {
	State struct {
		Deposits []struct {
			Balance Price `json:"balance"`
		} `json:"deposits"`
	} `json:"state"`
}

// uactPerACT is the escrow's micro-denomination scale: 1 ACT = 1e6 uact.
const uactPerACT = 1e6

// Deposit is the total deposited into escrow, in ACT — the value a user
// configures. It sums deposits[] rather than reading the escrow's `funds`,
// which is the *remaining* balance and decays as the lease settles: a decayed
// 4.87 read against a configured 5.0 would replace a live paid deployment.
//
// A malformed amount is an error rather than a skipped term, because a
// silently smaller total has that same destructive effect.
func (d DeploymentStatus) Deposit() (float64, error) {
	total := new(big.Rat)
	for _, dep := range d.Escrow.State.Deposits {
		amount, err := dep.Balance.Rat()
		if err != nil {
			return 0, err
		}
		total.Add(total, amount)
	}
	act, _ := total.Quo(total, big.NewRat(uactPerACT, 1)).Float64()
	return act, nil
}

type Deployment struct {
	ID DeploymentID `json:"id"`
	// State is "active" or "closed". A closed deployment keeps returning 200
	// forever, so Read must treat "closed" exactly like a 404.
	State string `json:"state"`
	Hash  string `json:"hash"`
	// created_at is deliberately absent: it is a chain block height, not a
	// timestamp, and exposing it as one would mislead.
}

type DeploymentID struct {
	Owner string `json:"owner"`
	Dseq  string `json:"dseq"`
}

type Lease struct {
	ID    LeaseID `json:"id"`
	State string  `json:"state"`
	Price Price   `json:"price"`
	// Status is null once the lease closes.
	Status *LeaseStatus `json:"status"`
	// The sibling "reason" field is deliberately not decoded: it read
	// "lease_closed_invalid" on a healthy active lease, so it is not a signal.
}

// LeaseStatus keys services by name. The API never returns an array here.
type LeaseStatus struct {
	Services map[string]Service `json:"services"`
}

type Service struct {
	Name      string `json:"name"`
	Available int    `json:"available"`
	Total     int    `json:"total"`
	// URIs are bare hostnames with no scheme, exposed verbatim.
	URIs              []string `json:"uris"`
	Replicas          int      `json:"replicas"`
	UpdatedReplicas   int      `json:"updated_replicas"`
	ReadyReplicas     int      `json:"ready_replicas"`
	AvailableReplicas int      `json:"available_replicas"`
}

// DeploymentList is one page of GET /v1/deployments. The API excludes closed
// deployments from the listing entirely, so any state filtering is client-side.
type DeploymentList struct {
	// ponytail: elements are assumed to match GET /v1/deployments/{dseq}. The
	// recorded page is empty — the probe listed after closing its only
	// deployment — so the element shape is still unverified, and akash_deployments
	// (Task 10) now consumes it on that assumption: a different element shape
	// decodes to zero-valued entries rather than an error. Upgrade path: record a
	// non-empty page against a live account and tighten this.
	Deployments []DeploymentStatus `json:"deployments"`
	Pagination  Pagination         `json:"pagination"`
}

type Pagination struct {
	Total   int  `json:"total"`
	Skip    int  `json:"skip"`
	Limit   int  `json:"limit"`
	HasMore bool `json:"hasMore"`
}

// ListDeployments returns one page of deployments. skip and limit are honoured
// server-side.
func (c *Client) ListDeployments(ctx context.Context, skip, limit int) (*DeploymentList, error) {
	query := url.Values{
		"skip":  {strconv.Itoa(skip)},
		"limit": {strconv.Itoa(limit)},
	}

	var out envelope[DeploymentList]
	if err := c.do(ctx, http.MethodGet, "/v1/deployments?"+query.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// UpdateDeployment replaces the SDL in place. Non-resource changes keep the
// lease; a resource change is rejected with 422 and leaves the deployment
// untouched, so the caller can always attempt the update and surface a refusal
// verbatim rather than predicting it.
func (c *Client) UpdateDeployment(ctx context.Context, dseq, sdl string) (*DeploymentStatus, error) {
	body := envelope[sdlRequest]{Data: sdlRequest{SDL: sdl}}

	var out envelope[DeploymentStatus]
	if err := c.do(ctx, http.MethodPut, "/v1/deployments/"+url.PathEscape(dseq), body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// DeleteDeployment closes a deployment and stops billing. It is idempotent:
// an already-closed deployment answers 400 "Deployment closed" (not 404), and
// both that and a genuine 404 count as success. The rule lives here because
// both destroy and create's best-effort close depend on it.
func (c *Client) DeleteDeployment(ctx context.Context, dseq string) error {
	err := c.do(ctx, http.MethodDelete, "/v1/deployments/"+url.PathEscape(dseq), nil, nil)

	var apiErr *APIError
	if errors.As(err, &apiErr) {
		alreadyGone := apiErr.StatusCode == http.StatusNotFound ||
			(apiErr.StatusCode == http.StatusBadRequest && strings.Contains(apiErr.Message, "Deployment closed"))
		if alreadyGone {
			return nil
		}
	}
	return err
}

// CreateLease accepts a bid. The manifest is the string CreateDeployment
// returned, passed back verbatim — never re-encoded.
func (c *Client) CreateLease(ctx context.Context, manifest string, id LeaseID) (*DeploymentStatus, error) {
	type leaseRef struct {
		Dseq     string `json:"dseq"`
		Gseq     int    `json:"gseq"`
		Oseq     int    `json:"oseq"`
		Provider string `json:"provider"`
	}
	// Not `data`-wrapped: /v1/leases is the one write that takes a bare body.
	body := struct {
		Manifest string     `json:"manifest"`
		Leases   []leaseRef `json:"leases"`
	}{
		Manifest: manifest,
		Leases:   []leaseRef{{Dseq: id.Dseq, Gseq: id.Gseq, Oseq: id.Oseq, Provider: id.Provider}},
	}

	var out envelope[DeploymentStatus]
	if err := c.do(ctx, http.MethodPost, "/v1/leases", body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// GetDeployment reads one deployment, its leases and their service status.
func (c *Client) GetDeployment(ctx context.Context, dseq string) (*DeploymentStatus, error) {
	var out envelope[DeploymentStatus]
	if err := c.do(ctx, http.MethodGet, "/v1/deployments/"+url.PathEscape(dseq), nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// Attributes are a provider's advertised key/value pairs, flattened from the
// API's array of {key, value, auditedBy}. Keys are unique per provider and all
// values are strings, so the flattening is lossless apart from auditedBy —
// dropped because the top-level IsAudited already carries audit status.
type Attributes map[string]string

func (a *Attributes) UnmarshalJSON(data []byte) error {
	var pairs []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(data, &pairs); err != nil {
		return err
	}
	flat := make(Attributes, len(pairs))
	for _, p := range pairs {
		flat[p.Key] = p.Value
	}
	*a = flat
	return nil
}

// Provider is one entry from GET /v1/providers. Only a useful subset of the
// ~50 returned fields is decoded; Attributes is the escape hatch for the rest
// of what a provider advertises.
type Provider struct {
	Owner      string     `json:"owner"`
	Name       string     `json:"name"`
	HostURI    string     `json:"hostUri"`
	IsOnline   bool       `json:"isOnline"`
	IsAudited  bool       `json:"isAudited"`
	Attributes Attributes `json:"attributes"`
	// The three region vocabularies are kept separate and unnormalised.
	// Attributes["region"] is the one SDL placement matches; these two are
	// geo-IP and self-declared metadata and must not stand in for it.
	IPRegion       string `json:"ipRegion"`
	IPCountry      string `json:"ipCountry"`
	LocationRegion string `json:"locationRegion"`

	Uptime1d        float64 `json:"uptime1d"`
	LeaseCount      int     `json:"leaseCount"`
	DeploymentCount int     `json:"deploymentCount"`
	LastCheckDate   string  `json:"lastCheckDate"`
}

// ListProviders returns every known provider. The endpoint ignores query
// parameters — it answered identically to ?region=, ?owner= and ?isOnline= —
// so every filter is applied client-side.
func (c *Client) ListProviders(ctx context.Context) ([]Provider, error) {
	// The only endpoint that returns a bare array rather than a data envelope.
	var out []Provider
	if err := c.do(ctx, http.MethodGet, "/v1/providers", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
