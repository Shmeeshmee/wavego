package storetest

import (
	"fmt"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The wide seed's fixed facts (SeedWide).
const (
	ProjectC     = "gamma"       // the third project of SeedWide
	RepoC        = "/seed/gamma" // its repository
	ModelB       = "claude-sonnet-4-5"
	WideRuns     = 39   // plan runs; the land run comes on top
	WideMergedPR = 7    // the pull request run 9 opened and the land run merged
	WideOpenPR   = 8    // the pull request run 12 opened; still open
	WideLandCost = 0.40 // the cost of the land run's one session
)

// WideStart is when SeedWide's first run starts: a Monday, 09:00 UTC. Run i starts i*42 hours later, so the
// plan runs span ten weeks and start at varying hours.
var WideStart = time.Date(2026, 9, 21, 9, 0, 0, 0, time.UTC)

// WideRun is what SeedWide wrote for one run: the facts a test computes its expected answers from.
type WideRun struct {
	ID, Project, Repo, Prefix, Kind, Status string
	Model, Effort                           string // of every session of a plan run
	Started, Ended                          time.Time
	PRURL                                   string
	PRMerged                                bool
	Resumes                                 int
	Budget                                  float64   // run.started's budget; 0: none
	StopBy                                  string    // who drained or stopped the run ("budget", "stop"); "" nobody
	Packages                                []WidePkg // in their order; an integration session last
}

// WidePkg is one package (or integration session) of a WideRun.
type WidePkg struct {
	ID            core.PackageID
	Integration   bool
	Model, Effort string
	Class         string // as queued: "bare", "stack", "svc:db"; "" for an integration
	Verdict       string // a core.Pkg* status; running and pending in the run still going
	Cost          float64
	Tokens        int64 // in + out + cache read + cache write
	Duration      time.Duration
	Waits         int
	QueueWait     time.Duration
	Estimate      int64 // from mem.peak, as the history keeps it
	Peak          int64
	Ended         time.Time // zero while it runs
	Tools         map[string]time.Duration
	Checks        []core.CheckRow // Name, OK, Duration and Wait
	Stage         string          // the stage it failed at; "" for the others
	Sessions      int             // sessions started
	ReworkCost    float64         // what the sessions that did not end it cost
	Pressure      int             // sessions the memory pressure guard stopped
	PressureCost  float64         // what they cost
	PressureTime  time.Duration   // and lasted
	RateLimits    int             // sessions that ended on a rate limit
	Paused        time.Duration   // the pause after them
	Started       time.Time       // its first session's start; zero when it never started
	// v1.7: the type the plan in run.json gives it ("" none; an integration has none), the turns of its
	// sessions, and its brief's size without and with inlined reads (pkg.queued).
	Type                          string
	Turns                         int
	BriefBytes, BriefInlinedBytes int
}

// Cost is the sum of the costs of the run's packages and sessions.
func (r WideRun) Cost() float64 {
	var c float64
	for _, p := range r.Packages {
		c += p.Cost
	}
	return c
}

func wideProject(i int) (string, string) {
	switch i % 3 {
	case 0:
		return ProjectA, RepoA
	case 1:
		return ProjectB, RepoB
	}
	return ProjectC, RepoC
}

// SeedWide writes about forty runs into the store at home and returns what it wrote, plan runs in order of
// start and the land run last. Plan run i (0 to WideRuns-1):
//
//	project alpha, beta, gamma by i%3 (repositories RepoA, RepoB, RepoC); model Model when i is even, else
//	ModelB; effort medium when i%4 < 2, else high; prefix "w<i>"; packages 1.1 to 1.(1+i%3), one after another.
//	Package j is queued as bare, stack, svc:db by j; waits i%4 minutes; its session lasts j*20 minutes; costs
//	(i+1)/10 + j/100 dollars; tools Read (1 s), and Bash (2 s) for j=2; check "go test" (4 s per j) passes,
//	and for i%5==0 a "go vet" (2 s) fails first on 1.1; peak j GiB + i MiB against an estimate of 2j GiB.
//	For i%5==2, package 1.1 has two sessions, the second resumed. For i%4==1 the "go test" check waited 30 s
//	for a check slot. Checks run a minute into the package's first session.
//	For i in 1, 23, 34, package 1.1's first session ends on a rate limit (queue.paused), the run pauses 10
//	minutes and a resumed session finishes it. For i%11==7 (7, 18, 29), the memory pressure guard stops the
//	first session of the last package, which waits 2 minutes in the queue again and starts afresh.
//	Status: i%7==3 stopped: run 3's last package failed at verify, run 10's timed out, run 17's ran out of
//	memory, run 24 reached its budget (its last package failed), run 31's integration failed (its packages
//	done); i%13==6 interrupted (its last package interrupted), run 19 by the owner (`wavego stop`);
//	the last run (38) is still running (1.1 done, 1.2 in its session, 1.3 pending); the others finished,
//	with an integration session (5 minutes, 0.05 dollars) after their packages.
//	Run 9 (alpha) opened pull request WideMergedPR, which the land run merged; run 12 (alpha) opened
//	WideOpenPR, still open.
//
// v1.7: every package session has 10 turns, an integration session 3. Package j is queued with a brief of
// 1000*j bytes, 3000*j with its inlined reads. The plan in run.json gives runs of alpha and beta the header
// "# type: feature" (gamma none), package 1.2 the type "tests", and package 1.1 of runs 4, 14, 24, 34 the type
// "docs". For i%4==0, package 1.3 runs on ModelB (run i's other packages on Model).
//
// The land run of RepoA starts 12 hours after run 13: pr-7 merged after one session (WideLandCost), pr-8
// skipped.
func SeedWide(t testing.TB, home string) []WideRun {
	t.Helper()
	clk := core.NewFakeClock(WideStart)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatalf("storetest.SeedWide: %v", err)
	}
	defer st.Close()
	var out []WideRun
	var land WideRun
	for i := 0; i < WideRuns; i++ {
		out = append(out, wideRun(t, st, clk, i))
		if i == 13 { // the clock only moves forward: the land run is written in its place in time
			land = wideLand(t, st, clk, WideStart.Add(13*42*time.Hour+12*time.Hour))
		}
	}
	out = append(out, land)
	for i := range out {
		if out[i].PRURL == LandPRBase+fmt.Sprint(WideMergedPR) {
			out[i].PRMerged = true
		}
	}
	return out
}

func wideRun(t testing.TB, st *store.Store, clk *core.FakeClock, i int) WideRun {
	t.Helper()
	project, repo := wideProject(i)
	w := WideRun{Project: project, Repo: repo, Prefix: fmt.Sprintf("w%02d", i), Kind: core.RunKindPlan,
		Model: Model, Effort: "medium", Started: WideStart.Add(time.Duration(i) * 42 * time.Hour), Status: core.RunFinished}
	if i%2 == 1 {
		w.Model = ModelB
	}
	if i%4 >= 2 {
		w.Effort = "high"
	}
	running := i == WideRuns-1
	switch {
	case running:
		w.Status = core.RunRunning
	case i%7 == 3:
		w.Status = core.RunStopped
	case i%13 == 6:
		w.Status = core.RunInterrupted
	}
	n := 1 + i%3
	var ids []core.PackageID
	for j := 1; j <= n; j++ {
		ids = append(ids, core.PackageID(fmt.Sprintf("1.%d", j)))
	}
	if i == 24 {
		w.Budget, w.StopBy = 2, "budget"
	}
	if i == 19 {
		w.StopBy = "stop"
	}
	failInteg := i == 31
	rateLimited := i == 1 || i == 23 || i == 34
	clk.Set(w.Started)
	pl := &core.Plan{Dir: "docs/" + w.Prefix, Prefix: w.Prefix, Base: "main", Batches: [][]core.PackageID{ids}}
	if project != ProjectC {
		pl.DefaultType = "feature"
	}
	for _, id := range ids {
		pk := core.Package{ID: id, Title: "Package " + string(id)}
		switch {
		case id == "1.2":
			pk.Type = "tests"
		case id == "1.1" && i%10 == 4:
			pk.Type = "docs"
		}
		pl.Packages = append(pl.Packages, pk)
	}
	r, err := st.CreateRun(core.RunMeta{Repo: repo, PlanDir: "docs/" + w.Prefix, Prefix: w.Prefix, Feature: "feat/" + w.Prefix, Plan: pl})
	if err != nil {
		t.Fatalf("storetest.SeedWide: %v", err)
	}
	w.ID = r.ID()
	s := &seeder{t: t, clk: clk, r: r}
	s.emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: project, Repo: repo, Plan: "docs/" + w.Prefix,
		Prefix: w.Prefix, Feature: "feat/" + w.Prefix, PR: core.PRPlan, Max: 3, Argv: []string{"wavego", "run"},
		Batches: [][]core.PackageID{ids}, Budget: w.Budget})
	s.emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: ids, BaseHead: "0000"})
	for j, id := range ids {
		j++
		if running && j == 3 { // never queued
			w.Packages = append(w.Packages, WidePkg{ID: id, Verdict: core.PkgPending})
			break
		}
		p := WidePkg{ID: id, Model: w.Model, Effort: w.Effort, Class: []string{"", "bare", "stack", "svc:db"}[j],
			Waits: 1, QueueWait: time.Duration(i%4) * time.Minute, Estimate: int64(2*j) << 30,
			Peak: int64(j)<<30 + int64(i)<<20, Tools: map[string]time.Duration{},
			BriefBytes: 1000 * j, BriefInlinedBytes: 3000 * j}
		if j == 3 && i%4 == 0 {
			p.Model = ModelB
		}
		pk, _ := pl.Package(id)
		p.Type = pk.Type
		if p.Type == "" {
			p.Type = pl.DefaultType
		}
		var services []string
		if j == 3 {
			services = []string{"db"}
		}
		s.emit(core.EvPkgQueued, 1, id, core.PkgQueuedData{Lease: "l-" + string(id), Estimate: p.Estimate, Class: p.Class, Services: services,
			BriefBytes: p.BriefBytes, BriefInlinedBytes: p.BriefInlinedBytes})
		clk.Advance(p.QueueWait)
		s.emit(core.EvPkgAdmitted, 1, id, core.PkgAdmittedData{WaitedMS: p.QueueWait.Milliseconds()})
		// How each session after the first follows the one before: "resume", "ratelimit" (the earlier one
		// ended on a rate limit), "pressure" (the guard stopped the earlier one).
		var kinds []string
		switch {
		case i%5 == 2 && j == 1:
			kinds = []string{"", "resume"}
		case rateLimited && j == 1:
			kinds = []string{"", "ratelimit"}
		case i%11 == 7 && j == n:
			kinds = []string{"", "pressure"}
		default:
			kinds = []string{""}
		}
		sessions := len(kinds)
		dur := time.Duration(j) * 20 * time.Minute
		cost := float64(i+1)/10 + float64(j)/100
		in, outTok := int64(1000*(i+1)+100*j), int64(100*j)
		p.Started = s.emit(core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: p.Model, Effort: w.Effort,
			SessionID: "s-" + string(id)})
		p.Sessions = 1
		tools := []struct {
			name string
			d    time.Duration
		}{{"Read", time.Second}}
		if j == 2 {
			tools = append(tools, struct {
				name string
				d    time.Duration
			}{"Bash", 2 * time.Second})
		}
		for k, tl := range tools {
			tid := fmt.Sprintf("t%d", k)
			s.emit(core.EvToolStarted, 1, id, core.ToolStartedData{ID: tid, Name: tl.name, Summary: tl.name + " a file"})
			s.emit(core.EvToolFinished, 1, id, core.ToolFinishedData{ID: tid, OK: true, DurationMS: tl.d.Milliseconds()})
			p.Tools[tl.name] += tl.d
		}
		if running && j == 2 {
			p.Verdict, p.Estimate, p.Peak = core.PkgRunning, 0, 0 // no mem.peak yet
			w.Packages = append(w.Packages, p)
			continue
		}
		failLast := j == n && w.Status == core.RunStopped && !failInteg
		if failLast {
			p.Stage = map[int]string{3: core.StageVerify, 10: core.StageTimeout, 17: core.StageOOM}[i]
		}
		clk.Advance(time.Minute) // the checks run a minute into the first session
		checks := []core.CheckRow{{Name: "go test", OK: true, Duration: time.Duration(4*j) * time.Second}}
		if i%4 == 1 {
			checks[0].Wait = 30 * time.Second
		}
		if i%5 == 0 && j == 1 {
			checks = append([]core.CheckRow{{Name: "go vet", OK: false, Duration: 2 * time.Second}}, checks...)
		}
		for _, c := range checks {
			exit := 0
			if !c.OK {
				exit = 1
			}
			s.emit(core.EvCheckFinished, 1, id, core.CheckFinishedData{Name: c.Name, OK: c.OK, Exit: exit,
				DurationMS: c.Duration.Milliseconds(), Log: "checks/1.log", WaitMS: c.Wait.Milliseconds()})
		}
		p.Checks = checks
		for k := 1; k <= sessions; k++ {
			part := dur / time.Duration(sessions)
			u := usage(in/int64(sessions), outTok/int64(sessions), cost/float64(sessions), p.Model)
			if k > 1 {
				resumed := kinds[k-1] != "pressure"
				if resumed {
					w.Resumes++
				}
				s.emit(core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: p.Model, Effort: w.Effort,
					SessionID: "s-" + string(id), Resumed: resumed})
				p.Sessions++
			}
			if k == 1 {
				clk.Advance(part - time.Minute)
			} else {
				clk.Advance(part)
			}
			last := k == sessions
			ex := core.SessionExitedData{DurationMS: part.Milliseconds(), Turns: 10, TerminalReason: "completed", Usage: u}
			if last && failLast && p.Stage == core.StageTimeout {
				ex.Timeout, ex.Exit = "total", 1
			}
			if last && failLast && p.Stage == core.StageOOM {
				ex.OOM, ex.Exit = true, 137
			}
			if !last {
				switch kinds[k] {
				case "ratelimit":
					ex.RateLimited = true
					p.RateLimits++
				case "pressure":
					ex.Pressure, ex.Signal = true, "SIGTERM"
					p.Pressure++
					p.PressureCost += u.CostUSD
					p.PressureTime += part
				}
			}
			exited := s.emit(core.EvSessionExited, 1, id, ex)
			p.Turns += ex.Turns
			p.Cost += u.CostUSD
			p.Tokens += u.Total()
			p.Duration += part
			if !last || failLast {
				p.ReworkCost += u.CostUSD
			}
			if last {
				continue
			}
			switch kinds[k] {
			case "ratelimit":
				until := exited.Add(10 * time.Minute)
				s.emit(core.EvSessionRateLimited, 1, id, core.SessionRateLimitedData{ResetsAt: until.Format(time.RFC3339), Message: "limit reached"})
				s.emit(core.EvQueuePaused, 0, "", core.QueuePausedData{Until: until.Format(time.RFC3339), Reason: "rate limit"})
				clk.Set(until)
				p.Paused = s.clk.Now().Sub(exited)
			case "pressure":
				s.emit(core.EvMemPressure, 0, "", core.MemPressureData{Available: 1 << 30, Floor: 2 << 30, StoppedPkg: id, StoppedBytes: p.Peak})
				clk.Advance(2 * time.Minute)
				s.emit(core.EvPkgAdmitted, 1, id, core.PkgAdmittedData{WaitedMS: (2 * time.Minute).Milliseconds()})
				p.Waits++
				p.QueueWait += 2 * time.Minute
			}
		}
		s.emit(core.EvMemPeak, 1, id, core.MemPeakData{CgroupBytes: p.Peak, Estimate: p.Estimate})
		p.Verdict = core.PkgDone
		if failLast {
			p.Verdict = core.PkgFailed
		}
		if j == n && w.Status == core.RunInterrupted {
			p.Verdict = core.PkgInterrupted
		}
		if j == n && w.StopBy != "" {
			s.emit(core.EvRunDraining, 0, "", core.ByData{By: w.StopBy})
		}
		p.Ended = s.emit(core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: p.Verdict, Stage: p.Stage, Commit: "c0ffee"})
		w.Packages = append(w.Packages, p)
	}
	if running {
		return w
	}
	if w.Status == core.RunFinished || failInteg {
		ip := core.IntegrationPkg(1)
		u := usage(100, 50, 0.05, w.Model)
		s.emit(core.EvIntegrationStarted, 1, ip, core.IntegrationStartedData{PreHead: "aaaa"})
		started := s.emit(core.EvSessionStarted, 1, ip, core.SessionStartedData{Kind: "integration", Model: w.Model, Effort: w.Effort, SessionID: "s-int"})
		clk.Advance(5 * time.Minute)
		s.emit(core.EvSessionExited, 1, ip, core.SessionExitedData{DurationMS: (5 * time.Minute).Milliseconds(), Turns: 3, Usage: u})
		ip16 := WidePkg{ID: ip, Integration: true, Model: w.Model, Effort: w.Effort, Verdict: core.PkgDone, Cost: u.CostUSD,
			Tokens: u.Total(), Duration: 5 * time.Minute, Sessions: 1, Started: started, Turns: 3}
		fin := core.IntegrationFinishedData{OK: true, Head: "bbbb"}
		if failInteg {
			fin = core.IntegrationFinishedData{Stage: core.StageIntegration, Reason: "the tests fail after the merge"}
			ip16.Verdict, ip16.Stage, ip16.ReworkCost = core.PkgFailed, core.StageIntegration, u.CostUSD
		}
		ip16.Ended = s.emit(core.EvIntegrationFinished, 1, ip, fin)
		s.emit(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: !failInteg})
		w.Packages = append(w.Packages, ip16)
		if i == 9 || i == 12 {
			number := WideMergedPR
			if i == 12 {
				number = WideOpenPR
			}
			w.PRURL = LandPRBase + fmt.Sprint(number)
			s.emit(core.EvPushDone, 0, "", core.PushDoneData{Branch: "feat/" + w.Prefix, Head: "bbbb"})
			s.emit(core.EvPROpened, 0, "", core.PROpenedData{Mode: core.PRPlan, URL: w.PRURL, Base: "main", Head: "feat/" + w.Prefix})
		}
	}
	var reason string
	if i == 24 {
		reason = fmt.Sprintf("the run's cost $%.2f reached its budget of $%.2f", w.Cost(), w.Budget)
	}
	w.Ended = s.emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: w.Status, Reason: reason})
	return w
}

// wideLand writes SeedWide's land run of RepoA, started at at.
func wideLand(t testing.TB, st *store.Store, clk *core.FakeClock, at time.Time) WideRun {
	t.Helper()
	clk.Set(at)
	r, err := st.CreateRun(core.RunMeta{Repo: RepoA, Prefix: core.LandPrefix})
	if err != nil {
		t.Fatalf("storetest.SeedWide: %v", err)
	}
	w := WideRun{ID: r.ID(), Project: ProjectA, Repo: RepoA, Prefix: core.LandPrefix, Kind: core.RunKindLand,
		Status: core.RunFinished, Model: Model, Effort: "medium", Started: at}
	s := &seeder{t: t, clk: clk, r: r}
	merged, open := core.LandPkg(WideMergedPR), core.LandPkg(WideOpenPR)
	prs := []core.PackageID{merged, open}
	s.emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: ProjectA, Repo: RepoA, Prefix: core.LandPrefix,
		Max: 2, Argv: []string{"wavego", "land"}, Batches: [][]core.PackageID{prs}})
	s.emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: prs, BaseHead: "0000"})
	s.emit(core.EvLandRead, 0, merged, core.LandReadData{Number: WideMergedPR, Answer: "approved", Action: "fix_merge", Reason: "approved"})
	s.emit(core.EvLandRead, 0, open, core.LandReadData{Number: WideOpenPR, Answer: "none", Action: "skip", Reason: "not reviewed"})
	skippedAt := s.emit(core.EvPkgFinalized, 1, open, core.PkgFinalizedData{Verdict: core.VerdictSkipped, Reason: "not reviewed"})
	p := WidePkg{ID: merged, Model: Model, Effort: "medium", Class: "bare", Waits: 1, QueueWait: time.Second,
		Estimate: 2 << 30, Duration: 10 * time.Minute, Tools: map[string]time.Duration{}}
	s.emit(core.EvPkgQueued, 1, merged, core.PkgQueuedData{Lease: "l-land", Estimate: p.Estimate, Class: p.Class})
	clk.Advance(p.QueueWait)
	s.emit(core.EvPkgAdmitted, 1, merged, core.PkgAdmittedData{WaitedMS: p.QueueWait.Milliseconds()})
	p.Started = s.emit(core.EvSessionStarted, 1, merged, core.SessionStartedData{Kind: "package", Model: Model, Effort: "medium", SessionID: "s-land"})
	p.Sessions = 1
	clk.Advance(p.Duration)
	u := usage(1000, 100, WideLandCost, Model)
	s.emit(core.EvSessionExited, 1, merged, core.SessionExitedData{DurationMS: p.Duration.Milliseconds(), Turns: 5,
		TerminalReason: "completed", Usage: u})
	p.Cost, p.Tokens = u.CostUSD, u.Total()
	s.emit(core.EvLandMerged, 0, merged, core.LandMergedData{Number: WideMergedPR, Method: "squash", BranchDeleted: true})
	p.Verdict = core.PkgMerged
	p.Ended = s.emit(core.EvPkgFinalized, 1, merged, core.PkgFinalizedData{Verdict: core.VerdictMerged, Reason: "merged by squash"})
	w.Packages = append(w.Packages, p, WidePkg{ID: open, Verdict: core.PkgSkipped, Ended: skippedAt, Tools: map[string]time.Duration{}})
	w.Ended = s.emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	return w
}
