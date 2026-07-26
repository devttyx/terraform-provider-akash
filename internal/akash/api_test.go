package akash

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// request records what the client actually sent.
type request struct {
	method string
	path   string
	query  url.Values
	body   string
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "probe", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return body
}

// fixtureClient serves testdata/probe/<fixture> for every request and records
// the last one, so each method is exercised against its recorded response.
func fixtureClient(t *testing.T, status int, fixture string) (*Client, *request) {
	t.Helper()
	body := readFixture(t, fixture)

	rec := &request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		*rec = request{method: r.Method, path: r.URL.Path, query: r.URL.Query(), body: strings.TrimSpace(string(sent))}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write(body)
	}))
	t.Cleanup(srv.Close)

	c := New(srv.URL, "k", "ua", 2*time.Second)
	c.backoff = time.Millisecond
	return c, rec
}

func TestCreateDeployment(t *testing.T) {
	c, rec := fixtureClient(t, http.StatusCreated, "create_deployment.json")

	got, err := c.CreateDeployment(context.Background(), "version: \"2.0\"", 5)
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}

	if rec.method != http.MethodPost || rec.path != "/v1/deployments" {
		t.Errorf("request = %s %s, want POST /v1/deployments", rec.method, rec.path)
	}
	if want := `{"data":{"sdl":"version: \"2.0\"","deposit":5}}`; rec.body != want {
		t.Errorf("body = %s, want %s", rec.body, want)
	}
	if got.Dseq != "1785046161516" {
		t.Errorf("Dseq = %q, want 1785046161516", got.Dseq)
	}
	if !strings.HasPrefix(got.Manifest, `[{"name":"dcloud","services":[`) {
		t.Errorf("Manifest = %.40q..., want the raw manifest string passed through verbatim", got.Manifest)
	}
	if want := "539E3BD22079D5351457AE734EB4520EB18F8B2822F194C2FB9EA071A19F288A"; got.SignTx.Hash != want {
		t.Errorf("SignTx.Hash = %q, want %q", got.SignTx.Hash, want)
	}
}

func TestListBids(t *testing.T) {
	c, rec := fixtureClient(t, http.StatusOK, "bids.json")

	bids, err := c.ListBids(context.Background(), "1785046161516")
	if err != nil {
		t.Fatalf("ListBids: %v", err)
	}

	if rec.method != http.MethodGet || rec.path != "/v1/bids" {
		t.Errorf("request = %s %s, want GET /v1/bids", rec.method, rec.path)
	}
	if got := rec.query.Get("dseq"); got != "1785046161516" {
		t.Errorf("dseq query = %q, want 1785046161516", got)
	}
	if len(bids) != 8 {
		t.Fatalf("len(bids) = %d, want 8", len(bids))
	}

	// The bid the probe actually leased: cheapest of the eight.
	want := Bid{
		ID: LeaseID{
			Owner:    "akash1fev4msa9lyr7sunglfwpz8krke737zu6e9zjl5",
			Dseq:     "1785046161516",
			Gseq:     1,
			Oseq:     1,
			Provider: "akash1sevd2ymtty3dpq9ycxgkhuzzk4fe6mchqdwd4e",
			Bseq:     0,
		},
		State: "open",
		Price: Price{Denom: "uact", Amount: "0.383802000000000000"},
	}
	if got := bids[7]; got != want {
		t.Errorf("bids[7] = %+v, want %+v", got, want)
	}
}

func TestCreateLease(t *testing.T) {
	c, rec := fixtureClient(t, http.StatusOK, "create_lease.json")

	id := LeaseID{
		Owner:    "akash1fev4msa9lyr7sunglfwpz8krke737zu6e9zjl5",
		Dseq:     "1785046161516",
		Gseq:     1,
		Oseq:     1,
		Provider: "akash1sevd2ymtty3dpq9ycxgkhuzzk4fe6mchqdwd4e",
		Bseq:     0,
	}
	got, err := c.CreateLease(context.Background(), "[{\"name\":\"dcloud\"}]", id)
	if err != nil {
		t.Fatalf("CreateLease: %v", err)
	}

	if rec.method != http.MethodPost || rec.path != "/v1/leases" {
		t.Errorf("request = %s %s, want POST /v1/leases", rec.method, rec.path)
	}
	// The lease payload is not `data`-wrapped, and carries only the four
	// identifiers the API accepts.
	want := `{"manifest":"[{\"name\":\"dcloud\"}]","leases":[{"dseq":"1785046161516","gseq":1,"oseq":1,"provider":"akash1sevd2ymtty3dpq9ycxgkhuzzk4fe6mchqdwd4e"}]}`
	if rec.body != want {
		t.Errorf("body  = %s\nwant = %s", rec.body, want)
	}

	if got.Deployment.State != "active" {
		t.Errorf("deployment State = %q, want active", got.Deployment.State)
	}
	if len(got.Leases) != 1 || got.Leases[0].State != "active" {
		t.Fatalf("Leases = %+v, want one active lease", got.Leases)
	}
	if got.Leases[0].ID.Provider != id.Provider {
		t.Errorf("lease Provider = %q, want %q", got.Leases[0].ID.Provider, id.Provider)
	}
}

func TestGetDeployment(t *testing.T) {
	tests := []struct {
		name        string
		fixture     string
		wantState   string
		wantLease   string
		wantService *Service // nil once the lease is closed and status disappears
	}{
		{
			name:      "active deployment",
			fixture:   "get_deployment.json",
			wantState: "active",
			wantLease: "active",
			wantService: &Service{
				Name:              "web",
				Available:         1,
				Total:             1,
				URIs:              []string{"d1dsod7b7hekp1gnq458kcin2g.ingress.jjozzietech.com.au"},
				Replicas:          1,
				UpdatedReplicas:   1,
				ReadyReplicas:     1,
				AvailableReplicas: 1,
			},
		},
		{
			name:      "closed deployment still returns 200",
			fixture:   "get_deployment_closed.json",
			wantState: "closed",
			wantLease: "closed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := fixtureClient(t, http.StatusOK, tc.fixture)

			got, err := c.GetDeployment(context.Background(), "1785046161516")
			if err != nil {
				t.Fatalf("GetDeployment: %v", err)
			}

			if rec.method != http.MethodGet || rec.path != "/v1/deployments/1785046161516" {
				t.Errorf("request = %s %s, want GET /v1/deployments/1785046161516", rec.method, rec.path)
			}
			if got.Deployment.ID.Dseq != "1785046161516" {
				t.Errorf("Dseq = %q, want 1785046161516", got.Deployment.ID.Dseq)
			}
			if got.Deployment.ID.Owner != "akash1fev4msa9lyr7sunglfwpz8krke737zu6e9zjl5" {
				t.Errorf("Owner = %q", got.Deployment.ID.Owner)
			}
			if got.Deployment.State != tc.wantState {
				t.Errorf("State = %q, want %q", got.Deployment.State, tc.wantState)
			}
			if len(got.Leases) != 1 {
				t.Fatalf("len(Leases) = %d, want 1", len(got.Leases))
			}

			lease := got.Leases[0]
			if lease.State != tc.wantLease {
				t.Errorf("lease State = %q, want %q", lease.State, tc.wantLease)
			}
			if lease.ID.Gseq != 1 || lease.ID.Oseq != 1 {
				t.Errorf("lease gseq/oseq = %d/%d, want 1/1", lease.ID.Gseq, lease.ID.Oseq)
			}
			if want := (Price{Denom: "uact", Amount: "0.383802000000000000"}); lease.Price != want {
				t.Errorf("lease Price = %+v, want %+v", lease.Price, want)
			}

			if tc.wantService == nil {
				if lease.Status != nil {
					t.Errorf("lease Status = %+v, want nil for a closed lease", lease.Status)
				}
				return
			}
			if lease.Status == nil {
				t.Fatal("lease Status = nil, want services")
			}
			svc, ok := lease.Status.Services["web"]
			if !ok {
				t.Fatalf("services keys = %v, want a \"web\" key (services is an object, never an array)", lease.Status.Services)
			}
			if !reflect.DeepEqual(svc, *tc.wantService) {
				t.Errorf("service = %+v, want %+v", svc, *tc.wantService)
			}
		})
	}
}

func TestUpdateDeployment(t *testing.T) {
	t.Run("accepted update preserves the lease", func(t *testing.T) {
		c, rec := fixtureClient(t, http.StatusOK, "update_deployment.json")

		got, err := c.UpdateDeployment(context.Background(), "1785046161516", "version: \"2.0\"")
		if err != nil {
			t.Fatalf("UpdateDeployment: %v", err)
		}

		if rec.method != http.MethodPut || rec.path != "/v1/deployments/1785046161516" {
			t.Errorf("request = %s %s, want PUT /v1/deployments/1785046161516", rec.method, rec.path)
		}
		// No deposit: an update must not restate the escrow.
		if want := `{"data":{"sdl":"version: \"2.0\""}}`; rec.body != want {
			t.Errorf("body = %s, want %s", rec.body, want)
		}
		if got.Deployment.State != "active" {
			t.Errorf("State = %q, want active", got.Deployment.State)
		}
		if want := "YcRQYgsxz3P3wndtd+bpE3/YV1twyxliBZ2l2/0kJe0="; got.Deployment.Hash != want {
			t.Errorf("Hash = %q, want the post-update hash %q", got.Deployment.Hash, want)
		}
		if len(got.Leases) != 1 || got.Leases[0].State != "active" {
			t.Fatalf("Leases = %+v, want the original lease still active", got.Leases)
		}
	})

	t.Run("resource change is rejected atomically", func(t *testing.T) {
		c, _ := fixtureClient(t, http.StatusUnprocessableEntity, "update_resources.json")

		_, err := c.UpdateDeployment(context.Background(), "1785046161516", "version: \"2.0\"")

		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("err = %v, want *APIError", err)
		}
		if apiErr.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("StatusCode = %d, want 422", apiErr.StatusCode)
		}
		// The API names the offending group and service better than we could.
		if !strings.Contains(apiErr.Message, `service "web": CPU resources mismatch`) {
			t.Errorf("Message = %q, want the API's own cross-validation detail", apiErr.Message)
		}
	})
}

func TestListDeployments(t *testing.T) {
	c, rec := fixtureClient(t, http.StatusOK, "list_deployments.json")

	got, err := c.ListDeployments(context.Background(), 10, 20)
	if err != nil {
		t.Fatalf("ListDeployments: %v", err)
	}

	if rec.method != http.MethodGet || rec.path != "/v1/deployments" {
		t.Errorf("request = %s %s, want GET /v1/deployments", rec.method, rec.path)
	}
	if s, l := rec.query.Get("skip"), rec.query.Get("limit"); s != "10" || l != "20" {
		t.Errorf("skip/limit = %q/%q, want 10/20", s, l)
	}
	// The probe listed after closing: the API excludes closed deployments, so
	// an empty page is the recorded response.
	if len(got.Deployments) != 0 {
		t.Errorf("Deployments = %+v, want empty", got.Deployments)
	}
	if want := (Pagination{}); got.Pagination != want {
		t.Errorf("Pagination = %+v, want %+v", got.Pagination, want)
	}
}

func TestDeleteDeployment(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		fixture string
		wantErr bool
	}{
		{name: "closes the deployment", status: http.StatusOK, fixture: "delete_deployment.json"},
		{
			// A second destroy must not fail: the API reports an already-closed
			// deployment as 400, not 404.
			name:    "already closed is success",
			status:  http.StatusBadRequest,
			fixture: "errors/400_deployment_closed.json",
		},
		{
			name:    "already gone is success",
			status:  http.StatusNotFound,
			fixture: "errors/404_deployment_not_found.json",
		},
		{
			name:    "an unrelated 400 still fails",
			status:  http.StatusBadRequest,
			fixture: "errors/400_dseq_not_bigint.json",
			wantErr: true,
		},
		{
			name:    "an auth failure still fails",
			status:  http.StatusUnauthorized,
			fixture: "errors/401_invalid_key.json",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := fixtureClient(t, tc.status, tc.fixture)

			err := c.DeleteDeployment(context.Background(), "1785046161516")
			if gotErr := err != nil; gotErr != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if rec.method != http.MethodDelete || rec.path != "/v1/deployments/1785046161516" {
				t.Errorf("request = %s %s, want DELETE /v1/deployments/1785046161516", rec.method, rec.path)
			}
		})
	}
}

func TestListProviders(t *testing.T) {
	c, rec := fixtureClient(t, http.StatusOK, "providers.json")

	got, err := c.ListProviders(context.Background())
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}

	if rec.method != http.MethodGet || rec.path != "/v1/providers" {
		t.Errorf("request = %s %s, want GET /v1/providers", rec.method, rec.path)
	}
	// /v1/providers is the one endpoint with no `data` wrapper.
	if len(got) != 21 {
		t.Fatalf("len(providers) = %d, want 21", len(got))
	}

	online := 0
	for _, p := range got {
		if p.IsOnline {
			online++
		}
	}
	if online != 12 {
		t.Errorf("online providers = %d, want 12", online)
	}

	t.Run("attributes flatten to a map", func(t *testing.T) {
		p := got[0]
		if p.Owner != "akash14jpkk4n5daspcjdzsrylgw38lj9xug2nznqnu2" {
			t.Errorf("Owner = %q", p.Owner)
		}
		if p.HostURI != "https://daniel1q84.iptime.org" {
			t.Errorf("HostURI = %q", p.HostURI)
		}
		if p.IsOnline || p.IsAudited {
			t.Errorf("IsOnline/IsAudited = %v/%v, want false/false", p.IsOnline, p.IsAudited)
		}
		// auditedBy is dropped: isAudited already carries audit status.
		want := Attributes{"region": "us-west-demo-daniel"}
		if !reflect.DeepEqual(p.Attributes, want) {
			t.Errorf("Attributes = %v, want %v", p.Attributes, want)
		}
	})

	t.Run("a provider with no attributes", func(t *testing.T) {
		if p := got[11]; len(p.Attributes) != 0 {
			t.Errorf("Attributes = %v, want empty", p.Attributes)
		}
	})

	t.Run("region comes from the attributes, not geo-IP", func(t *testing.T) {
		// This provider advertises no region attribute but does report a
		// geo-IP region and a location region; neither may stand in for it.
		p := got[4]
		if r := p.Attributes["region"]; r != "" {
			t.Errorf("Attributes[region] = %q, want empty", r)
		}
		if p.IPRegion != "California" {
			t.Errorf("IPRegion = %q, want California", p.IPRegion)
		}
		if p.LocationRegion != "na-us-west" {
			t.Errorf("LocationRegion = %q, want na-us-west", p.LocationRegion)
		}
	})
}

func TestDeposit(t *testing.T) {
	// escrow with the given funds/deposits, everything else trimmed away.
	escrow := func(funds, deposits string) string {
		return `{"data":{"escrow_account":{"state":{"funds":[` + funds + `],"deposits":[` + deposits + `]}}}}`
	}
	amount := func(a string) string { return `{"denom":"uact","amount":"` + a + `"}` }
	deposit := func(a string) string { return `{"source":"grant","balance":` + amount(a) + `}` }

	tests := []struct {
		name    string
		fixture string
		raw     string
		want    float64
		wantErr bool
	}{
		{name: "recorded deposit of 5 ACT", fixture: "get_deployment.json", want: 5},
		{name: "closed deployment has no deposits", fixture: "get_deployment_closed.json", want: 0},
		{
			// A skipped term would under-report the deposit, which is just as
			// destructive as reading the decayed funds.
			name:    "malformed amount errors rather than under-reporting",
			raw:     escrow(amount("0"), deposit("not-a-number")),
			wantErr: true,
		},
		{
			name: "sums every deposit",
			raw:  escrow(amount("7500000.000000000000000000"), deposit("5000000.000000000000000000")+","+deposit("2500000.000000000000000000")),
			want: 7.5,
		},
		{
			// funds decays as the lease settles; reading it would present a
			// changed prior and replace a live paid deployment.
			name: "ignores decayed funds",
			raw:  escrow(amount("4870000.000000000000000000"), deposit("5000000.000000000000000000")),
			want: 5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.raw)
			if tc.fixture != "" {
				raw = readFixture(t, tc.fixture)
			}

			var out envelope[DeploymentStatus]
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			got, err := out.Data.Deposit()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Deposit() = %v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Deposit(): %v", err)
			}
			if got != tc.want {
				t.Errorf("Deposit() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPriceRat(t *testing.T) {
	tests := []struct {
		amount  string
		want    string // exact decimal, proving no float rounding
		wantErr bool
	}{
		{amount: "0.383802000000000000", want: "191901/500000"},
		{amount: "5000000.000000000000000000", want: "5000000"},
		{amount: "0.100000000000000001", want: "100000000000000001/1000000000000000000"},
		{amount: "not-a-number", wantErr: true},
		{amount: "", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.amount, func(t *testing.T) {
			got, err := Price{Denom: "uact", Amount: tc.amount}.Rat()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Rat() = %v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Rat(): %v", err)
			}
			if got.RatString() != tc.want {
				t.Errorf("Rat() = %s, want %s", got.RatString(), tc.want)
			}
		})
	}
}
