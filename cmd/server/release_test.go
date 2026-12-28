package main

import "testing"

func TestDashboardVersion(t *testing.T) {
	for _, v := range []string{"1.1.0-beta.1", "v1.1.0-beta.1"} {
		t.Setenv("KIKI_RELEASE", v)
		if got := (dashboardData{}).Version(); got != "v1.1.0-beta.1" {
			t.Fatal(got)
		}
	}
}
