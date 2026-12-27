package main

import "testing"

func TestRestartBranch(t *testing.T) {
	w := workflow{Name: "test", Nodes: []workflowNode{
		{Template: "a", When: "always", State: "SUCCESS", Job: "a"},
		{Template: "b", When: "success", Parent: 1, State: "FAILED", Job: "b", Attempts: []string{"old"}},
		{Template: "c", When: "failure", Parent: 2, State: "SUCCESS", Job: "c"},
		{Template: "d", When: "success", Parent: 2, State: "SKIPPED"},
		{Template: "e", When: "success", Parent: 1, State: "SUCCESS", Job: "e"},
	}}
	if !w.restartAt(2) || !w.Nodes[0].Retained || !w.Nodes[4].Retained {
		t.Fatal(w)
	}
	for _, n := range w.Nodes[1:4] {
		if n.Job != "" || n.State != "" || len(n.Attempts) != 0 || n.Retained {
			t.Fatal(n)
		}
	}
	w.Nodes[1].State = "SUCCESS"
	if workflowNext(w.Nodes[2], w.Nodes) != "SKIPPED" || workflowNext(w.Nodes[3], w.Nodes) != "READY" {
		t.Fatal(w)
	}
	if (workflow{Name: "forged", Nodes: []workflowNode{{Template: "a", When: "always", Retained: true}}}).valid() {
		t.Fatal("injected retained state")
	}
}

func TestRollbackBranch(t *testing.T) {
	parent := workflowNode{Template: "deploy", When: "always"}
	undo := workflowNode{Template: "undo", When: "rollback", Parent: 1}
	flow := workflow{Name: "deploy", Nodes: []workflowNode{parent, undo}}
	if !flow.valid() {
		t.Fatal(flow)
	}
	flow.Nodes = append(flow.Nodes, undo)
	if flow.valid() {
		t.Fatal("duplicate rollback")
	}
	parent.Job = "j"
	for state, want := range map[string]string{"FAILED": "READY", "SUCCESS": "SKIPPED", "DRYRUN_FAILED": "SKIPPED", "VALIDATION_FAILED": "SKIPPED", "RUNNING": "WAITING", "SKIPPED": "SKIPPED"} {
		parent.State = state
		if got := workflowNext(undo, []workflowNode{parent}); got != want {
			t.Fatal(state, got)
		}
	}
	parent.State = "FAILED"
	parent.Retries = 1
	if workflowNext(undo, []workflowNode{parent}) != "WAITING" {
		t.Fatal("retry pending")
	}
}

func TestJoin(t *testing.T) {
	w := workflow{Name: "join", Nodes: []workflowNode{{Template: "a", When: "always"}, {Template: "b", When: "always"}, {Template: "c", Parent: 1, When: "success"}}}
	for _, join := range [][]int{{0}, {1}, {2, 2}, {3}, {-1}} {
		w.Nodes[2].Join = join
		if w.valid() {
			t.Fatal(join)
		}
	}
	w.Nodes[2].Join = []int{2}
	if !w.valid() {
		t.Fatal("valid join rejected")
	}
	for _, tc := range [][5]string{
		{"FAILED", "RUNNING", "WAITING", "WAITING", "WAITING"},
		{"SUCCESS", "SUCCESS", "READY", "SKIPPED", "READY"},
		{"SKIPPED", "SUCCESS", "READY", "SKIPPED", "READY"},
		{"SKIPPED", "SKIPPED", "SKIPPED", "SKIPPED", "SKIPPED"},
		{"SUCCESS", "DRYRUN_FAILED", "SKIPPED", "READY", "READY"},
		{"VALIDATION_FAILED", "SKIPPED", "SKIPPED", "READY", "READY"},
	} {
		w.Nodes[0].State, w.Nodes[1].State = tc[0], tc[1]
		for i, c := range []string{"success", "failure", "always"} {
			w.Nodes[2].When = c
			if got := workflowNext(w.Nodes[2], w.Nodes); got != tc[i+2] {
				t.Fatal(tc, c, got)
			}
		}
	}
}

func TestWorkflowBranches(t *testing.T) {
	w := workflow{Name: "branch", Nodes: []workflowNode{{Template: "a", When: "always"}, {Template: "b", Parent: 1, When: "success"}, {Template: "c", Parent: 1, When: "failure"}}}
	if !w.valid() {
		t.Fatal("valid fork rejected")
	}
	for _, tc := range []struct{ status, success, failure string }{
		{"GENERATED", "WAITING", "WAITING"}, {"APPROVED", "WAITING", "WAITING"}, {"SUCCESS", "READY", "SKIPPED"}, {"FAILED", "SKIPPED", "READY"}, {"SKIPPED", "SKIPPED", "SKIPPED"}} {
		w.Nodes[0].State = tc.status
		if workflowNext(w.Nodes[1], w.Nodes) != tc.success || workflowNext(w.Nodes[2], w.Nodes) != tc.failure {
			t.Fatal(tc)
		}
	}
	w.Nodes[0].State = ""
	w.Nodes[1].Parent = 2
	if w.valid() {
		t.Fatal("self reference")
	}
	w.Nodes[1].Parent = 1
	w.Nodes[0].Job = "forged"
	if w.valid() {
		t.Fatal("external job injection")
	}
}
