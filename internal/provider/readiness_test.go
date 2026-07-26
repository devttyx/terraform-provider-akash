package provider

import (
	"reflect"
	"testing"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

func status(services map[string]akash.Service) *akash.DeploymentStatus {
	return &akash.DeploymentStatus{
		Leases: []akash.Lease{{State: "active", Status: &akash.LeaseStatus{Services: services}}},
	}
}

func TestEvaluateReadinessWorkerWithoutEndpoint(t *testing.T) {
	// A service with no `global: true` expose reports no URIs. It must still
	// reach ready, or every queue worker hangs until bid_timeout.
	got := EvaluateReadiness(status(map[string]akash.Service{
		"worker": {Name: "worker", Total: 1, ReadyReplicas: 1},
	}))

	if !got.Ready {
		t.Errorf("Ready = false, want true (short: %v)", got.Short)
	}
	if len(got.Endpoints) != 0 {
		t.Errorf("Endpoints = %v, want none", got.Endpoints)
	}
}

func TestEvaluateReadinessNothingReportedIsNotReady(t *testing.T) {
	// Right after the lease is created the provider has not reported any
	// service yet. "every reported service is ready" is vacuously true there,
	// which would end the readiness poll before anything had started.
	for name, s := range map[string]*akash.DeploymentStatus{
		"no leases":        {},
		"lease no status":  {Leases: []akash.Lease{{State: "active"}}},
		"status no serves": status(nil),
	} {
		if EvaluateReadiness(s).Ready {
			t.Errorf("%s: Ready = true, want false", name)
		}
	}
}

func TestEvaluateReadinessNamesShortServices(t *testing.T) {
	// "web" is fully ready and has an endpoint; the other two are short. The
	// names must come back sorted — the API keys services in a map, so an
	// unsorted answer would reorder between polls.
	got := EvaluateReadiness(status(map[string]akash.Service{
		"web":    {Name: "web", Total: 1, ReadyReplicas: 1, URIs: []string{"a.example.com"}},
		"queue":  {Name: "queue", Total: 3, ReadyReplicas: 1},
		"worker": {Name: "worker", Total: 2, ReadyReplicas: 0},
	}))

	if got.Ready {
		t.Error("Ready = true, want false")
	}
	if want := []string{"queue", "worker"}; !reflect.DeepEqual(got.Short, want) {
		t.Errorf("Short = %v, want %v", got.Short, want)
	}
}
