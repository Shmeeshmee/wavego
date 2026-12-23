package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// liveFlowCLI is a fake with the seeded flow (a merged, b stuck) and a plan c, at 01:00 local time.
func liveFlowCLI(t *testing.T, l func(at func(int) time.Time) flow.LiveFinish) *fakeFlowCLI {
	t.Helper()
	f := newFakeFlowCLI(t)
	f.seed()
	st := f.states[flowID]
	st.Meta.Plans = append(st.Meta.Plans, "c")
	st.Plans = append(st.Plans, flow.PlanState{Name: "c", State: flow.PlanRunning, Run: "c-20261220-130100"})
	f.states[flowID] = st
	now := time.Date(2026, 12, 20, 1, 0, 0, 0, time.Local)
	old := flowNow
	t.Cleanup(func() { flowNow = old })
	flowNow = func() time.Time { return now }
	flowFuncs.Live = func(d flow.Deps, st flow.State, at time.Time) flow.LiveFinish {
		if d.Store.Home != f.home || st.ID != flowID || !at.Equal(now) {
			t.Errorf("Live got %s %v", st.ID, at)
		}
		return l(func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) })
	}
	return f
}

func hasLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l+"\n") {
			t.Errorf("no line %q in:\n%s", l, out)
		}
	}
}

func TestFlowStatusPrintsTheFinish(t *testing.T) {
	f := liveFlowCLI(t, func(at func(int) time.Time) flow.LiveFinish {
		s := flow.Span{Low: at(50), Mid: at(150), High: at(250)}
		return flow.LiveFinish{Finish: s, Cost: [3]float64{70, 92, 120}, Basis: "from 33 past packages, if nothing else takes the queue",
			Plans: []flow.PlanFinish{{Plan: "c", Start: flow.Span{Low: at(-9), Mid: at(-9), High: at(-9)}, Finish: s}}}
	})
	out, err := flowCmd(t, "flow", "status", flowID)
	if err != nil {
		t.Fatal(err)
	}
	hasLines(t, out, "target main\n  done about 03:30 (01:50 to 05:10), about $92; from 33 past packages, if nothing else takes the queue",
		"run c-20261220-130100\n      done about 03:30 (01:50 to 05:10)")
	if n := strings.Count(out, "done about"); n != 2 {
		t.Errorf("%d finishes; the merged plan has one:\n%s", n, out)
	}
	if last := f.envFor[len(f.envFor)-1]; last != flowRepoB {
		t.Errorf("the finish was read with the deps of %q", last)
	}
	if out, err = flowCmd(t, "flow", "status", flowID, "--json"); err != nil {
		t.Fatal(err)
	}
	var got mcp.FlowStatusOut
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Finish == nil || got.Finish.Cost != 92 || got.Finish.At.IsZero() ||
		got.Plans[0].Finish != nil || got.Plans[2].Finish == nil {
		t.Errorf("--json: %v %s", err, out)
	}
}

func TestFlowStatusPrintsThatItWaitsForYou(t *testing.T) {
	liveFlowCLI(t, func(at func(int) time.Time) flow.LiveFinish {
		s := flow.Span{Low: at(50), Mid: at(150), High: at(250)}
		return flow.LiveFinish{Finish: s, You: true, Plans: []flow.PlanFinish{{Plan: "b", Why: "waits for you"}, {Plan: "c", Finish: s}}}
	})
	out, err := flowCmd(t, "flow", "status", flowID)
	if err != nil {
		t.Fatal(err)
	}
	hasLines(t, out, "  waits for you; the rest done about 03:30 (01:50 to 05:10)", "      no time yet: waits for you\n      CI failed")
}

// A repository that cannot be opened is the reason there is no finish; the flow is still shown.
func TestFlowStatusWithoutTheRepository(t *testing.T) {
	liveFlowCLI(t, func(func(int) time.Time) flow.LiveFinish {
		t.Error("Live was asked")
		return flow.LiveFinish{}
	})
	open := flowEnv
	flowEnv = func(cmd *cobra.Command, repo string) (flow.Deps, func(), error) {
		if repo != "" {
			return flow.Deps{}, nil, errors.New("not a git repository")
		}
		return open(cmd, repo)
	}
	out, err := flowCmd(t, "flow", "status", flowID)
	if err != nil {
		t.Fatal(err)
	}
	hasLines(t, out, "  no finish yet: the repository cannot be opened: not a git repository")
}
