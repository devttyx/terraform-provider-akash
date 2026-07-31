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

type envelope[T any] struct {
	Data T `json:"data"`
}

type CreateDeploymentResponse struct {
	Dseq     string `json:"dseq"`
	Manifest string `json:"manifest"`
	SignTx   struct {
		Hash string `json:"hash"`
	} `json:"signTx"`
}

type sdlRequest struct {
	SDL string `json:"sdl"`
	// json.Number keeps the user's decimal exactly as written on the wire;
	// float64 can't represent values like 0.1.
	Deposit json.Number `json:"deposit,omitempty"`
}

func (c *Client) CreateDeployment(ctx context.Context, sdl, deposit string) (*CreateDeploymentResponse, error) {
	body := envelope[sdlRequest]{Data: sdlRequest{SDL: sdl, Deposit: json.Number(deposit)}}

	var out envelope[CreateDeploymentResponse]
	if err := c.do(ctx, http.MethodPost, "/v1/deployments", body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

type LeaseID struct {
	Owner    string `json:"owner"`
	Dseq     string `json:"dseq"`
	Gseq     int    `json:"gseq"`
	Oseq     int    `json:"oseq"`
	Provider string `json:"provider"`
	Bseq     int    `json:"bseq"`
}

type Price struct {
	Denom  string `json:"denom"`
	Amount string `json:"amount"`
}

func (p Price) Rat() (*big.Rat, error) {
	r, ok := new(big.Rat).SetString(p.Amount)
	if !ok {
		return nil, fmt.Errorf("akash: cannot parse price amount %q as a number", p.Amount)
	}
	return r, nil
}

type Bid struct {
	ID    LeaseID `json:"id"`
	State string  `json:"state"`
	Price Price   `json:"price"`
}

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

type DeploymentStatus struct {
	Deployment Deployment `json:"deployment"`
	Leases     []Lease    `json:"leases"`
	Escrow     Escrow     `json:"escrow_account"`
}

type Escrow struct {
	State struct {
		Deposits []struct {
			Balance Price `json:"balance"`
		} `json:"deposits"`
	} `json:"state"`
}

const uactPerACT = 1e6

// Deposit returns the summed escrow deposits in ACT as an exact decimal
// string, e.g. "5" or "0.1"; uact is the 6-decimal base unit so six fractional
// digits are always exact.
func (d DeploymentStatus) Deposit() (string, error) {
	total := new(big.Rat)
	for _, dep := range d.Escrow.State.Deposits {
		amount, err := dep.Balance.Rat()
		if err != nil {
			return "", err
		}
		total.Add(total, amount)
	}
	act := total.Quo(total, big.NewRat(uactPerACT, 1)).FloatString(6)
	act = strings.TrimRight(act, "0")
	return strings.TrimSuffix(act, "."), nil
}

type Deployment struct {
	ID    DeploymentID `json:"id"`
	State string       `json:"state"`
	Hash  string       `json:"hash"`
}

type DeploymentID struct {
	Owner string `json:"owner"`
	Dseq  string `json:"dseq"`
}

type Lease struct {
	ID     LeaseID      `json:"id"`
	State  string       `json:"state"`
	Price  Price        `json:"price"`
	Status *LeaseStatus `json:"status"`
}

type LeaseStatus struct {
	Services map[string]Service `json:"services"`
}

type Service struct {
	Name              string   `json:"name"`
	Available         int      `json:"available"`
	Total             int      `json:"total"`
	URIs              []string `json:"uris"`
	Replicas          int      `json:"replicas"`
	UpdatedReplicas   int      `json:"updated_replicas"`
	ReadyReplicas     int      `json:"ready_replicas"`
	AvailableReplicas int      `json:"available_replicas"`
}

type DeploymentList struct {
	Deployments []DeploymentStatus `json:"deployments"`
	Pagination  Pagination         `json:"pagination"`
}

type Pagination struct {
	Total   int  `json:"total"`
	Skip    int  `json:"skip"`
	Limit   int  `json:"limit"`
	HasMore bool `json:"hasMore"`
}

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

func (c *Client) UpdateDeployment(ctx context.Context, dseq, sdl string) (*DeploymentStatus, error) {
	body := envelope[sdlRequest]{Data: sdlRequest{SDL: sdl}}

	var out envelope[DeploymentStatus]
	if err := c.do(ctx, http.MethodPut, "/v1/deployments/"+url.PathEscape(dseq), body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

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

func (c *Client) CreateLease(ctx context.Context, manifest string, id LeaseID) (*DeploymentStatus, error) {
	type leaseRef struct {
		Dseq     string `json:"dseq"`
		Gseq     int    `json:"gseq"`
		Oseq     int    `json:"oseq"`
		Provider string `json:"provider"`
	}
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

func (c *Client) GetDeployment(ctx context.Context, dseq string) (*DeploymentStatus, error) {
	var out envelope[DeploymentStatus]
	if err := c.do(ctx, http.MethodGet, "/v1/deployments/"+url.PathEscape(dseq), nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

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

type Provider struct {
	Owner          string     `json:"owner"`
	Name           string     `json:"name"`
	HostURI        string     `json:"hostUri"`
	IsOnline       bool       `json:"isOnline"`
	IsAudited      bool       `json:"isAudited"`
	Attributes     Attributes `json:"attributes"`
	IPRegion       string     `json:"ipRegion"`
	IPCountry      string     `json:"ipCountry"`
	LocationRegion string     `json:"locationRegion"`

	Uptime1d        float64 `json:"uptime1d"`
	LeaseCount      int     `json:"leaseCount"`
	DeploymentCount int     `json:"deploymentCount"`
	LastCheckDate   string  `json:"lastCheckDate"`
}

func (c *Client) ListProviders(ctx context.Context) ([]Provider, error) {
	var out []Provider
	if err := c.do(ctx, http.MethodGet, "/v1/providers", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
