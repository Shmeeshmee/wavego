package store_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/store"
)

func estimatePlan(t *testing.T, pr string) *core.Plan {
	t.Helper()
	rows := []string{
		"# prefix: est1",
		"# model: sonnet",
		"# effort: medium",
		"# type: backend",
		"# pr: " + pr,
		"# package\ttitle\tmodel\teffort\ttype",
		"0.1\tContracts\topus\thigh\tcontracts",
		"1.1\tStore\t-\t-\t-",
		"1.2\tPage\t-\tlow\tui",
		"2.1\tTests\thaiku\t-\t-",
		"# batch: 0.1",
		"# batch: 1.1 1.2",
		"# batch: 2.1",
	}
	p, err := plan.Parse([]byte(strings.Join(rows, "\n") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestShapeOfThreeBatches(t *testing.T) {
	got := store.ShapeOf(estimatePlan(t, "batch"), "proj", 3)
	want := core.PlanShape{
		Project: "proj",
		Items: []core.EstimateItem{
			{Model: "opus", Effort: "high", Type: "contracts", Batch: 0},
			{Model: "sonnet", Effort: "medium", Type: "backend", Batch: 1},
			{Model: "sonnet", Effort: "low", Type: "ui", Batch: 1},
			{Model: "haiku", Effort: "medium", Type: "backend", Batch: 2},
		},
		Batches: 3,
		Lanes:   3,
		PRs:     3,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ShapeOf:\n got %+v\nwant %+v", got, want)
	}
	if s := store.ShapeOf(estimatePlan(t, "plan"), "proj", 3); s.PRs != 1 {
		t.Fatalf("pr: plan opens %d pull requests, want 1", s.PRs)
	}
	if s := store.ShapeOf(estimatePlan(t, "none"), "proj", 3); s.PRs != 0 {
		t.Fatalf("pr: none opens %d pull requests, want 0", s.PRs)
	}
}

func TestShapeOfNoBatchLinesNoHeaders(t *testing.T) {
	p, err := plan.Parse([]byte("# prefix: est2\n1.1\t\tA\n1.2\t\tB\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := store.ShapeOf(p, "proj", 0)
	want := core.PlanShape{Project: "proj", Items: []core.EstimateItem{{}, {}}, Batches: 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ShapeOf:\n got %+v\nwant %+v", got, want)
	}
	if s := store.ShapeOf(nil, "proj", 2); s.Items != nil || s.Batches != 0 || s.Lanes != 2 {
		t.Fatalf("ShapeOf(nil) = %+v", s)
	}
}

func TestEstimatorStubs(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	var e core.Estimator = &store.Store{}
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if got := e.EstimatePlan(core.PlanShape{}, at); got.None == "" {
		t.Fatalf("EstimatePlan stub = %+v, want a None", got)
	}
	per, total := e.EstimateFlow([]core.PlanShape{{}, {}}, [][]int{{0, 1}}, at)
	if len(per) != 2 || per[0].None == "" || per[1].None == "" || total.None == "" {
		t.Fatalf("EstimateFlow stub = %+v, %+v", per, total)
	}
}
