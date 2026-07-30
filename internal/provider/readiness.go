package provider

import (
	"maps"
	"slices"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

type Readiness struct {
	Ready         bool
	Short         []string
	Endpoints     []string
	ReadyReplicas int
}

func EvaluateReadiness(s *akash.DeploymentStatus) Readiness {
	var r Readiness
	reported := 0
	for _, lease := range s.Leases {
		if lease.Status == nil {
			continue
		}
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
	r.Ready = reported > 0 && len(r.Short) == 0
	return r
}
