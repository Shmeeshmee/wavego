package brief

import (
	"strings"
	"testing"
)

func deployInput() DeployInput {
	return DeployInput{Repo: "app", Commit: "abc1234def", Base: "main", Workflow: "deploy-staging.yml",
		RunID: 9, Logs: map[string]string{"deploy": "boom"}, Worktree: "/w/app-deploy-abc1234",
		Branch: "fix/deploy-abc1234", ReportPath: "/r/report.md", BriefPath: "/r/brief.md"}
}

func TestDeployBrief(t *testing.T) {
	in := deployInput()
	out, err := Deploy(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Deploy fix brief: the staging deploy of app at abc1234", "Failed run: 9",
		"Round: 1", "## Job `deploy`", "boom", "on `fix/deploy-abc1234`", "into `main`", "`/r/report.md`"} {
		if !strings.Contains(out.Brief, want) {
			t.Errorf("brief lacks %q", want)
		}
	}
	if strings.Contains(out.Brief, "{") && strings.Contains(out.Brief, "{report}") {
		t.Error("a placeholder is left")
	}
	if !strings.Contains(out.Prompt, "/r/brief.md") || !strings.Contains(out.Prompt, "round 1") || out.Bytes != len(out.Brief) {
		t.Errorf("prompt %q bytes %d", out.Prompt, out.Bytes)
	}

	in.Logs = nil
	out, _ = Deploy(in)
	if !strings.Contains(out.Brief, "gh run view 9 --log-failed") {
		t.Error("no hint when no log was read")
	}

	big := strings.Repeat("0123456789abcdef\n", 2000) // 34 KB
	in.Logs = map[string]string{"deploy": "START\n" + big + "END"}
	in.Round, in.Earlier = 2, "it stopped: no idea"
	out, _ = Deploy(in)
	if strings.Contains(out.Brief, "START") || !strings.Contains(out.Brief, "END") || out.Biggest != PartJobs {
		t.Errorf("the log is not cut to its tail, or biggest %q", out.Biggest)
	}
	if !strings.Contains(out.Brief, "# Round 2") || !strings.Contains(out.Brief, "it stopped: no idea") {
		t.Error("round 2 lacks the earlier round's reason")
	}

	in = deployInput()
	in.Worktree = "relative"
	if _, err := Deploy(in); err == nil {
		t.Error("a relative worktree is accepted")
	}
	in = deployInput()
	in.Commit = ""
	if _, err := Deploy(in); err == nil {
		t.Error("an empty commit is accepted")
	}
}

func TestReadDeployReport(t *testing.T) {
	r := ReadDeployReport("```\nSTATUS: done\nCOMMIT: `9f8e7d6`\nCHANGED: the script used the wrong host;\nit uses the staging host now.\nCHECKS: make test passed\n```\n")
	if r.Status != DeployDone || r.Commit != "9f8e7d6" || r.Changed != "the script used the wrong host;\nit uses the staging host now." {
		t.Errorf("%+v", r)
	}
	r = ReadDeployReport("**STATUS:** outside\nCOMMIT: none\nOUTSIDE: the token expired\n")
	if r.Status != DeployOutside || r.Commit != "" || r.Outside != "the token expired" {
		t.Errorf("%+v", r)
	}
	r = ReadDeployReport("OUTSIDE: the server is down")
	if r.Status != DeployOutside {
		t.Errorf("%+v", r)
	}
	r = ReadDeployReport("STATUS: stopped\nCOMMIT: none\nSTOP REASON: no cause found\n")
	if r.Status != DeployStopped || r.Stop != "no cause found" {
		t.Errorf("%+v", r)
	}
	if r := ReadDeployReport(""); r.Status != "" || r.Commit != "" {
		t.Errorf("%+v", r)
	}
}
