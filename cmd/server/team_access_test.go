package main

import "testing"

func TestTeamAccess(t *testing.T) {
	policy := `{"검토":{"members":["kim","development","internal-service"],"grants":{"lab":["approve"]}}}`
	for _, tc := range []struct {
		user, inv, op string
		want          bool
	}{
		{"kim", "lab", "approve", true}, {"kim", "prod", "approve", false}, {"kim", "lab", "run", false}, {"Kim", "lab", "approve", false}, {"development", "lab", "approve", false}, {"internal-service", "lab", "approve", false},
	} {
		if ok, valid := teamAllows(policy, tc.user, tc.inv, tc.op); !valid || ok != tc.want {
			t.Fatal(tc)
		}
	}
	for _, raw := range []string{"null", " ", policy + "{}", "{", `{"ops":{}}`} {
		if ok, valid := teamAllows(raw, "kim", "lab", "approve"); ok || valid {
			t.Fatal(raw)
		}
	}
	if ok, valid := teamAllows("", "kim", "lab", "approve"); !ok || !valid {
		t.Fatal("legacy mode")
	}
}
