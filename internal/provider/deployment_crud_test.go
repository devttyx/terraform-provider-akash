package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

// --- mock API -------------------------------------------------------------

// mockAPI serves a handler per "METHOD /path" prefix and counts every hit, so a
// poll loop can be driven by the counter instead of by wall-clock time.
type mockAPI struct {
	t      *testing.T
	routes map[string]http.HandlerFunc
	hits   map[string]*atomic.Int64
}

func newMockAPI(t *testing.T, routes map[string]http.HandlerFunc) (*deploymentResource, *mockAPI) {
	t.Helper()
	client, m := mockClient(t, routes)
	return &deploymentResource{client: client}, m
}

// mockClient builds a client pointed at the mock server, for the data sources
// that have no resource to hang off.
func mockClient(t *testing.T, routes map[string]http.HandlerFunc) (*akash.Client, *mockAPI) {
	t.Helper()
	m := &mockAPI{t: t, routes: routes, hits: map[string]*atomic.Int64{}}
	for key := range routes {
		m.hits[key] = &atomic.Int64{}
	}

	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)

	return akash.New(srv.URL, "test-key", "test-ua", 5*time.Second), m
}

func (m *mockAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for key, h := range m.routes {
		method, prefix, _ := strings.Cut(key, " ")
		if r.Method == method && strings.HasPrefix(r.URL.Path, prefix) {
			m.hits[key].Add(1)
			w.Header().Set("Content-Type", "application/json")
			h(w, r)
			return
		}
	}
	m.t.Errorf("unrouted request: %s %s", r.Method, r.URL.Path)
	w.WriteHeader(http.StatusNotImplemented)
}

func (m *mockAPI) count(key string) int64 {
	m.t.Helper()
	c, ok := m.hits[key]
	if !ok {
		m.t.Fatalf("no route %q", key)
	}
	return c.Load()
}

// json replies with a fixed body and status.
func json(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}
}

// --- canned payloads ------------------------------------------------------

const (
	testDseq     = "1785046161516"
	testProvider = "akash1sevd2ymtty3dpq9ycxgkhuzzk4fe6mchqdwd4e"
	testSDL      = "version: \"2.0\"\nservices:\n  web:\n    image: nginx\n"

	createdBody = `{"data":{"dseq":"` + testDseq + `","manifest":"MANIFEST"}}`

	bidsBody = `{"data":[
	  {"bid":{"id":{"owner":"o","dseq":"` + testDseq + `","gseq":1,"oseq":1,"provider":"akash1expensive"},"state":"open","price":{"denom":"uact","amount":"9.0"}}},
	  {"bid":{"id":{"owner":"o","dseq":"` + testDseq + `","gseq":1,"oseq":1,"provider":"` + testProvider + `"},"state":"open","price":{"denom":"uact","amount":"0.383802000000000000"}}}
	]}`

	noBidsBody = `{"data":[]}`
)

// statusBody renders a GET /v1/deployments/{dseq} payload.
func statusBody(state string, ready, total int) string {
	return `{"data":{"deployment":{"id":{"owner":"o","dseq":"` + testDseq + `"},"state":"` + state + `"},
	  "leases":[{"id":{"owner":"o","dseq":"` + testDseq + `","gseq":1,"oseq":1,"provider":"` + testProvider + `"},
	    "state":"active","price":{"denom":"uact","amount":"0.383802000000000000"},
	    "status":{"services":{"web":{"name":"web","available":1,"total":` + itoa(total) + `,
	      "uris":["web.ingress.example.com"],"replicas":1,"ready_replicas":` + itoa(ready) + `}}}}],
	  "escrow_account":{"state":{"deposits":[{"balance":{"denom":"uact","amount":"5000000.000000000000000000"}}]}}}}`
}

func itoa(i int) string { return strconv.Itoa(i) }

// --- model plumbing -------------------------------------------------------

var testCtx = context.Background()

var timeoutAttrs = map[string]attr.Type{
	"create": types.StringType,
	"update": types.StringType,
	"delete": types.StringType,
}

func timeoutsNull() timeouts.Value {
	return timeouts.Value{Object: types.ObjectNull(timeoutAttrs)}
}

// timeoutsOf sets one timeout so a test never waits on the 30-minute default.
func timeoutsOf(t *testing.T, name, d string) timeouts.Value {
	t.Helper()
	attrs := map[string]attr.Value{
		"create": types.StringNull(),
		"update": types.StringNull(),
		"delete": types.StringNull(),
	}
	attrs[name] = types.StringValue(d)
	obj, diags := types.ObjectValue(timeoutAttrs, attrs)
	if diags.HasError() {
		t.Fatalf("build timeouts: %v", diags)
	}
	return timeouts.Value{Object: obj}
}

// plannedModel is a create plan: config values set, every computed value
// unknown, and the polling intervals short enough that a loop costs no
// measurable time.
func plannedModel() deploymentModel {
	return deploymentModel{
		SDL:             types.StringValue(testSDL),
		Deposit:         types.Float64Value(5),
		ProviderAddress: types.StringNull(),
		MaxBidPrice:     types.StringNull(),
		WaitForReady:    types.BoolValue(true),
		BidTimeout:      types.StringValue("200ms"),
		PollInterval:    types.StringValue("1ms"),

		ID:               types.StringUnknown(),
		Dseq:             types.StringUnknown(),
		SelectedProvider: types.StringUnknown(),
		Gseq:             types.Int64Unknown(),
		Oseq:             types.Int64Unknown(),
		LeaseID:          types.StringUnknown(),
		Price:            types.StringUnknown(),
		Status:           types.StringUnknown(),
		ReadyReplicas:    types.Int64Unknown(),
		Endpoint:         types.StringUnknown(),
		Endpoints:        types.ListUnknown(types.StringType),
		Timeouts:         timeoutsNull(),
	}
}

// storedModel is what prior state looks like for a live deployment.
func storedModel() deploymentModel {
	m := plannedModel()
	m.ID = types.StringValue(testDseq)
	m.Dseq = types.StringValue(testDseq)
	m.SelectedProvider = types.StringValue(testProvider)
	m.Gseq = types.Int64Value(1)
	m.Oseq = types.Int64Value(1)
	m.LeaseID = types.StringValue(testDseq + "/1/1/" + testProvider)
	m.Price = types.StringValue("0.383802000000000000uact")
	m.Status = types.StringValue("active")
	m.ReadyReplicas = types.Int64Value(1)
	m.Endpoint = types.StringValue("web.ingress.example.com")
	m.Endpoints, _ = types.ListValueFrom(testCtx, types.StringType, []string{"web.ingress.example.com"})
	return m
}

func nullState(t *testing.T) tfsdk.State {
	t.Helper()
	s := deploymentSchema(t)
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(testCtx), nil)}
}

func stateOf(t *testing.T, m deploymentModel) tfsdk.State {
	t.Helper()
	s := nullState(t)
	if diags := s.Set(testCtx, m); diags.HasError() {
		t.Fatalf("build state: %v", diags)
	}
	return s
}

func planOf(t *testing.T, m deploymentModel) tfsdk.Plan {
	t.Helper()
	s := stateOf(t, m)
	return tfsdk.Plan{Schema: s.Schema, Raw: s.Raw}
}

// diagString flattens diagnostics so a test can assert on their content.
func diagString(d diag.Diagnostics) string {
	var b strings.Builder
	for _, e := range d {
		b.WriteString(e.Summary() + ": " + e.Detail() + "\n")
	}
	return b.String()
}

// readModel decodes whatever the CRUD method wrote back.
func readModel(t *testing.T, s tfsdk.State) deploymentModel {
	t.Helper()
	var m deploymentModel
	if diags := s.Get(testCtx, &m); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	return m
}

// --- Task 7: Create -------------------------------------------------------

func TestCreateHappyPath(t *testing.T) {
	r, api := newMockAPI(t, map[string]http.HandlerFunc{
		"POST /v1/deployments": json(http.StatusCreated, createdBody),
		"GET /v1/bids":         json(http.StatusOK, bidsBody),
		"POST /v1/leases":      json(http.StatusOK, statusBody("active", 1, 1)),
		"GET /v1/deployments":  json(http.StatusOK, statusBody("active", 1, 1)),
	})

	resp := &fwresource.CreateResponse{State: nullState(t)}
	r.Create(testCtx, fwresource.CreateRequest{Plan: planOf(t, plannedModel())}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}
	if api.count("POST /v1/leases") != 1 {
		t.Errorf("leases created %d times, want 1", api.count("POST /v1/leases"))
	}

	got := readModel(t, resp.State)
	for _, tc := range []struct{ name, got, want string }{
		{"id", got.ID.ValueString(), testDseq},
		{"dseq", got.Dseq.ValueString(), testDseq},
		{"selected_provider", got.SelectedProvider.ValueString(), testProvider},
		{"lease_id", got.LeaseID.ValueString(), testDseq + "/1/1/" + testProvider},
		{"price", got.Price.ValueString(), "0.383802000000000000uact"},
		{"status", got.Status.ValueString(), "active"},
		{"endpoint", got.Endpoint.ValueString(), "web.ingress.example.com"},
		{"sdl", got.SDL.ValueString(), testSDL},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	if got.Gseq.ValueInt64() != 1 || got.Oseq.ValueInt64() != 1 {
		t.Errorf("gseq/oseq = %d/%d, want 1/1", got.Gseq.ValueInt64(), got.Oseq.ValueInt64())
	}
	if got.ReadyReplicas.ValueInt64() != 1 {
		t.Errorf("ready_replicas = %d, want 1", got.ReadyReplicas.ValueInt64())
	}
}

// TestCreateBidTimeoutClosesDeployment is the successful-close branch: the
// deployment exists and is billing, the close works, so nothing is left to
// manage and no state may be written.
func TestCreateBidTimeoutClosesDeployment(t *testing.T) {
	r, api := newMockAPI(t, map[string]http.HandlerFunc{
		"POST /v1/deployments":   json(http.StatusCreated, createdBody),
		"GET /v1/bids":           json(http.StatusOK, noBidsBody),
		"DELETE /v1/deployments": json(http.StatusOK, `{"data":{"success":true}}`),
	})

	resp := &fwresource.CreateResponse{State: nullState(t)}
	r.Create(testCtx, fwresource.CreateRequest{Plan: planOf(t, plannedModel())}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("Create succeeded with no bids, want an error")
	}
	if api.count("DELETE /v1/deployments") != 1 {
		t.Errorf("close attempts = %d, want 1", api.count("DELETE /v1/deployments"))
	}
	if !resp.State.Raw.IsNull() {
		t.Error("state was written after a successful close; the deployment no longer exists")
	}
	if !strings.Contains(diagString(resp.Diagnostics), testDseq) {
		t.Errorf("diagnostics do not name the closed dseq: %s", diagString(resp.Diagnostics))
	}
	if !strings.Contains(diagString(resp.Diagnostics), "no bid matched") {
		t.Errorf("diagnostics do not explain the bid timeout: %s", diagString(resp.Diagnostics))
	}
}

// TestCreateFailedCloseWritesState is the branch that leaks money if it is
// wrong: the deployment is live, the close failed, and only a later destroy can
// shut it down — which it can only do if the resource is in state.
func TestCreateFailedCloseWritesState(t *testing.T) {
	r, api := newMockAPI(t, map[string]http.HandlerFunc{
		"POST /v1/deployments": json(http.StatusCreated, createdBody),
		"GET /v1/bids":         json(http.StatusOK, bidsBody),
		"POST /v1/leases":      json(http.StatusOK, statusBody("active", 0, 1)),
		// Never reaches its replica count, so wait_for_ready times out.
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 0, 1)),
		// 403 is not retried by the transport, so the close fails at once.
		"DELETE /v1/deployments": json(http.StatusForbidden, `{"error":"ForbiddenError","message":"not authorized"}`),
	})

	plan := plannedModel()
	plan.Timeouts = timeoutsOf(t, "create", "200ms")

	resp := &fwresource.CreateResponse{State: nullState(t)}
	r.Create(testCtx, fwresource.CreateRequest{Plan: planOf(t, plan)}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("Create succeeded although the deployment never became ready")
	}
	if api.count("DELETE /v1/deployments") != 1 {
		t.Errorf("close attempts = %d, want 1", api.count("DELETE /v1/deployments"))
	}
	if resp.State.Raw.IsNull() {
		t.Fatal("no state written after a failed close: the live deployment is now unmanaged and billing forever")
	}
	if !resp.State.Raw.IsFullyKnown() {
		t.Fatal("partial state contains unknown values; Terraform cannot persist those")
	}

	got := readModel(t, resp.State)
	if got.Dseq.ValueString() != testDseq || got.ID.ValueString() != testDseq {
		t.Errorf("partial state dseq/id = %q/%q, want %q", got.Dseq.ValueString(), got.ID.ValueString(), testDseq)
	}
	if !got.LeaseID.IsNull() {
		t.Errorf("partial state records a lease_id %q, but no lease was established", got.LeaseID.ValueString())
	}
	if !strings.Contains(diagString(resp.Diagnostics), "destroy") {
		t.Errorf("diagnostics do not tell the user to destroy: %s", diagString(resp.Diagnostics))
	}
}

// --- Task 7: Read ---------------------------------------------------------

func TestReadRefreshesComputedFields(t *testing.T) {
	drifted := strings.Replace(statusBody("active", 1, 1), "web.ingress.example.com", "moved.ingress.example.com", 1)
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, drifted),
	})

	resp := &fwresource.ReadResponse{State: stateOf(t, storedModel())}
	r.Read(testCtx, fwresource.ReadRequest{State: stateOf(t, storedModel())}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Read: %v", resp.Diagnostics)
	}
	got := readModel(t, resp.State)
	if got.Endpoint.ValueString() != "moved.ingress.example.com" {
		t.Errorf("endpoint = %q, want the refreshed value", got.Endpoint.ValueString())
	}
	if got.Status.ValueString() != "active" {
		t.Errorf("status = %q, want active", got.Status.ValueString())
	}
	if got.SDL.ValueString() != testSDL {
		t.Errorf("sdl = %q, want it left alone at %q", got.SDL.ValueString(), testSDL)
	}
}

func TestReadRemovesMissingDeployment(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusNotFound, `{"error":"NotFoundError","message":"Deployment not found"}`),
	})

	resp := &fwresource.ReadResponse{State: stateOf(t, storedModel())}
	r.Read(testCtx, fwresource.ReadRequest{State: stateOf(t, storedModel())}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("a missing deployment is drift, not an error: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Error("state kept after a 404; the deployment is gone and must leave state")
	}
}

// TestReadRemovesClosedDeployment covers probe §5.2: a closed deployment
// answers 200 with state "closed" forever and never 404s, so a 404-only Read
// would keep a dead resource in state indefinitely.
func TestReadRemovesClosedDeployment(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, statusBody("closed", 0, 1)),
	})

	resp := &fwresource.ReadResponse{State: stateOf(t, storedModel())}
	r.Read(testCtx, fwresource.ReadRequest{State: stateOf(t, storedModel())}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("a closed deployment is drift, not an error: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Error("state kept for a closed deployment; closed must be treated exactly like a 404")
	}
}

// TestReadIgnoresServerSideSDL locks in the deliberate blind spot: out-of-band
// SDL changes are invisible. The API does not return sdl today, so the payload
// here carries one anyway — Read must ignore it rather than overwrite the
// user's configured value and manufacture a permanent diff.
func TestReadIgnoresServerSideSDL(t *testing.T) {
	withSDL := strings.Replace(statusBody("active", 1, 1),
		`"state":"active"}`, `"state":"active","sdl":"version: \"2.0\"\nservices:\n  web:\n    image: redis\n"}`, 1)

	if !strings.Contains(withSDL, "redis") {
		t.Fatal("payload has no server-side sdl; the test would prove nothing")
	}

	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, withSDL),
	})

	resp := &fwresource.ReadResponse{State: stateOf(t, storedModel())}
	r.Read(testCtx, fwresource.ReadRequest{State: stateOf(t, storedModel())}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Read: %v", resp.Diagnostics)
	}
	if got := readModel(t, resp.State).SDL.ValueString(); got != testSDL {
		t.Errorf("sdl = %q, want the configured %q: server-side SDL must never reach state", got, testSDL)
	}
}

// --- wiring ---------------------------------------------------------------

func TestResourceConfigure(t *testing.T) {
	client := akash.New("https://example.invalid", "k", "ua", time.Second)

	r := &deploymentResource{}
	resp := &fwresource.ConfigureResponse{}
	r.Configure(testCtx, fwresource.ConfigureRequest{ProviderData: client}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure: %v", resp.Diagnostics)
	}
	if r.client != client {
		t.Error("Configure did not wire the provider's client")
	}

	// Terraform calls Configure with no data during validate; that is not an error.
	bare := &deploymentResource{}
	bareResp := &fwresource.ConfigureResponse{}
	bare.Configure(testCtx, fwresource.ConfigureRequest{}, bareResp)
	if bareResp.Diagnostics.HasError() {
		t.Errorf("Configure with no provider data errored: %v", bareResp.Diagnostics)
	}
}

// --- Task 8: Update -------------------------------------------------------

const newSDL = "version: \"2.0\"\nservices:\n  web:\n    image: nginx:1.27\n"

func updatePlan() deploymentModel {
	m := storedModel()
	m.SDL = types.StringValue(newSDL)
	return m
}

func TestUpdateAccepted(t *testing.T) {
	var sent string
	r, api := newMockAPI(t, map[string]http.HandlerFunc{
		"PUT /v1/deployments": func(w http.ResponseWriter, req *http.Request) {
			body, _ := io.ReadAll(req.Body)
			sent = string(body)
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(statusBody("active", 1, 1)))
		},
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 1, 1)),
	})

	resp := &fwresource.UpdateResponse{State: stateOf(t, updatePlan())}
	r.Update(testCtx, fwresource.UpdateRequest{
		Plan:  planOf(t, updatePlan()),
		State: stateOf(t, storedModel()),
	}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if api.count("PUT /v1/deployments") != 1 {
		t.Errorf("PUT attempts = %d, want 1", api.count("PUT /v1/deployments"))
	}
	if !strings.Contains(sent, "nginx:1.27") {
		t.Errorf("PUT body did not carry the new SDL: %s", sent)
	}
	if got := readModel(t, resp.State); got.SDL.ValueString() != newSDL {
		t.Errorf("sdl = %q, want the updated %q", got.SDL.ValueString(), newSDL)
	}
	if got := readModel(t, resp.State); got.Status.ValueString() != "active" {
		t.Errorf("status = %q, want active", got.Status.ValueString())
	}
}

// TestUpdateRejected covers probe §5.4: a resource change is refused with 422
// and the deployment is left completely unharmed, so the prior state must
// survive intact and the user must be told to replace rather than retry.
func TestUpdateRejected(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"PUT /v1/deployments": json(http.StatusUnprocessableEntity,
			`{"error":"ValidationError","message":"manifest cross-validation error: group web: CPU resources mismatch"}`),
	})

	// The framework hands Update a response pre-loaded with the planned state.
	resp := &fwresource.UpdateResponse{State: stateOf(t, updatePlan())}
	r.Update(testCtx, fwresource.UpdateRequest{
		Plan:  planOf(t, updatePlan()),
		State: stateOf(t, storedModel()),
	}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("Update reported success although the API refused it")
	}
	text := diagString(resp.Diagnostics)
	for _, want := range []string{testDseq, "taint", "CPU resources mismatch"} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostics do not mention %q: %s", want, text)
		}
	}
	if got := readModel(t, resp.State).SDL.ValueString(); got != testSDL {
		t.Errorf("sdl = %q, want the prior %q: a refused update must not record the new SDL", got, testSDL)
	}
}

// TestUpdateAcceptedButNeverReadyWritesState covers the other half of the
// accepted update: the new SDL is applied and billing, so state must record it
// even though the readiness wait failed — and it must contain no unknowns,
// which Terraform refuses to persist.
func TestUpdateAcceptedButNeverReadyWritesState(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"PUT /v1/deployments": json(http.StatusOK, statusBody("active", 0, 1)),
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 0, 1)),
	})

	plan := updatePlan()
	plan.Timeouts = timeoutsOf(t, "update", "200ms")
	// What the framework really hands Update: the plan, with the volatile
	// computed values still unknown.
	planned := plan
	planned.Status = types.StringUnknown()
	planned.ReadyReplicas = types.Int64Unknown()
	planned.Endpoint = types.StringUnknown()
	planned.Endpoints = types.ListUnknown(types.StringType)

	resp := &fwresource.UpdateResponse{State: stateOf(t, planned)}
	r.Update(testCtx, fwresource.UpdateRequest{
		Plan:  planOf(t, planned),
		State: stateOf(t, storedModel()),
	}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("Update reported success although the deployment never became ready")
	}
	if !resp.State.Raw.IsFullyKnown() {
		t.Fatal("state contains unknown values; Terraform cannot persist those")
	}
	got := readModel(t, resp.State)
	if got.SDL.ValueString() != newSDL {
		t.Errorf("sdl = %q, want the applied %q: the update succeeded and is billing", got.SDL.ValueString(), newSDL)
	}
	if got.Status.ValueString() != "active" {
		t.Errorf("status = %q, want active", got.Status.ValueString())
	}
}

// --- Task 8: Delete -------------------------------------------------------

func TestDeleteClosesDeployment(t *testing.T) {
	r, api := newMockAPI(t, map[string]http.HandlerFunc{
		"DELETE /v1/deployments": json(http.StatusOK, `{"data":{"success":true}}`),
		"GET /v1/deployments":    json(http.StatusOK, statusBody("closed", 0, 1)),
	})

	resp := &fwresource.DeleteResponse{State: stateOf(t, storedModel())}
	r.Delete(testCtx, fwresource.DeleteRequest{State: stateOf(t, storedModel())}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Delete: %v", resp.Diagnostics)
	}
	if api.count("DELETE /v1/deployments") != 1 {
		t.Errorf("close attempts = %d, want 1", api.count("DELETE /v1/deployments"))
	}
}

// TestDeleteAlreadyGone re-runs a destroy against a deployment that is no
// longer there. Probe §5.3: a repeat DELETE answers 400 "Deployment closed",
// not 404, so both have to count as success.
func TestDeleteAlreadyGone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"404", http.StatusNotFound, `{"error":"NotFoundError","message":"Deployment not found"}`},
		{"400 closed", http.StatusBadRequest, `{"error":"BadRequestError","message":"Deployment closed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newMockAPI(t, map[string]http.HandlerFunc{
				"DELETE /v1/deployments": json(tc.status, tc.body),
				"GET /v1/deployments":    json(http.StatusNotFound, `{"message":"Deployment not found"}`),
			})

			resp := &fwresource.DeleteResponse{State: stateOf(t, storedModel())}
			r.Delete(testCtx, fwresource.DeleteRequest{State: stateOf(t, storedModel())}, resp)

			if resp.Diagnostics.HasError() {
				t.Fatalf("destroy of an already-gone deployment errored: %v", resp.Diagnostics)
			}
		})
	}
}

// TestDeletePollsUntilClosed proves the close is confirmed rather than assumed:
// the API accepts the DELETE while the deployment is still reported active for
// a few blocks, and destroy must not return until it is actually closed.
func TestDeletePollsUntilClosed(t *testing.T) {
	var gets atomic.Int64
	r, api := newMockAPI(t, map[string]http.HandlerFunc{
		"DELETE /v1/deployments": json(http.StatusOK, `{"data":{"success":true}}`),
		"GET /v1/deployments": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			if gets.Add(1) < 3 {
				w.Write([]byte(statusBody("active", 1, 1)))
				return
			}
			w.Write([]byte(statusBody("closed", 0, 1)))
		},
	})

	resp := &fwresource.DeleteResponse{State: stateOf(t, storedModel())}
	r.Delete(testCtx, fwresource.DeleteRequest{State: stateOf(t, storedModel())}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Delete: %v", resp.Diagnostics)
	}
	if n := api.count("GET /v1/deployments"); n < 3 {
		t.Errorf("polled %d times, want at least 3: Delete returned before the deployment was confirmed closed", n)
	}
}
