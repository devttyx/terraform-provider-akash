package provider

import (
	"maps"
	"slices"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

// Readiness is the verdict on a deployment's reported services.
type Readiness struct {
	Ready bool
	// Short names the services below their requested replica count, so a
	// timeout can say which ones held it up.
	Short []string
	// Endpoints are the services' URIs, recorded but never a readiness
	// condition — a worker with no `global: true` expose has none and must
	// still be able to reach ready.
	Endpoints []string
	// ReadyReplicas totals the ready replicas across every reported service.
	ReadyReplicas int
}

// EvaluateReadiness reports whether every service the deployment reports has
// reached its requested replica count.
func EvaluateReadiness(s *akash.DeploymentStatus) Readiness {
	var r Readiness
	reported := 0
	for _, lease := range s.Leases {
		if lease.Status == nil {
			continue
		}
		// Sorted, because the API keys services in a map: unsorted output would
		// reorder between polls and churn both the diagnostic and `endpoints`.
		for _, name := range slices.Sorted(maps.Keys(lease.Status.Services)) {
			svc := lease.Status.Services[name]
			reported++
			r.ReadyReplicas += svc.ReadyReplicas
			if svc.ReadyReplicas < svc.Total {
				r.Short = append(r.Short, name)
			}
			r.Endpoints = append(r.Endpoints, svc.URIs...)
		}
	}
	// A deployment that has reported nothing yet is not ready: "every reported
	// service is ready" is vacuously true before the provider reports at all.
	r.Ready = reported > 0 && len(r.Short) == 0
	return r
}
