package provider

import (
	"errors"
	"strings"
	"testing"
)

func TestPaidAcceptanceGate(t *testing.T) {
	for _, tc := range []struct {
		name         string
		tfAcc, paid  string
		wantExecuted bool
	}{
		{name: "nothing set"},
		{name: "TF_ACC alone", tfAcc: "1"},
		{name: "paid switch alone", paid: "1"},
		{name: "paid switch not exactly 1", tfAcc: "1", paid: "true"},
		{name: "both set", tfAcc: "1", paid: "1", wantExecuted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TF_ACC", tc.tfAcc)
			t.Setenv(paidTestsEnvVar, tc.paid)
			t.Setenv(apiKeyEnvVar, "gate-test-never-used")

			if got := gateLetsThrough(t); got != tc.wantExecuted {
				t.Errorf("gate let the paid test run = %v, want %v", got, tc.wantExecuted)
			}
		})
	}
}

func gateLetsThrough(t *testing.T) bool {
	t.Helper()
	executed := false
	t.Run("gate", func(t *testing.T) {
		requirePaidAcceptance(t)
		executed = true
	})
	return executed
}

func TestPaidAcceptanceGateNeedsAPIKey(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	t.Setenv(paidTestsEnvVar, "1")
	t.Setenv(apiKeyEnvVar, "")

	err := paidAcceptanceReady()
	if err == nil {
		t.Fatal("gate opened without an API key; the suite would fail deep inside an apply instead")
	}
	if errors.Is(err, errPaidTestsDisabled) {
		t.Errorf("missing key reported as a skip (%v); a silent skip reads as a pass", err)
	}
	if !strings.Contains(err.Error(), apiKeyEnvVar) {
		t.Errorf("error does not name the variable to set: %v", err)
	}
}
