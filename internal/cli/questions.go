package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The owner's inbox on the command line (v2.12 SPEC Q4): wavego questions lists, wavego answer answers.

// questionsEnv opens the inbox's Env: the config, the run store and this binary for detached resumes and
// polls; tests replace it to fake Exec and the forge.
var questionsEnv = func(cmd *cobra.Command) (questions.Env, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return questions.Env{}, nil, core.UsageErr(err)
	}
	printConfigWarnings(cmd, cfg)
	st, err := store.OpenWith(cfg.Home, store.Options{ReadDays: cfg.Retention.ReadDays, UnreadDays: cfg.Retention.UnreadDays})
	if err != nil {
		return questions.Env{}, nil, err
	}
	exe, _ := os.Executable()
	return questions.NewEnv(cfg, st, exe), func() { st.Close() }, nil
}

func newQuestionsCmd() *cobra.Command {
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "questions [--all] [--json]",
		Short: "The open questions of every allowed repository: what waits on you, and defaults to review",
		Args:  usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, closeEnv, err := questionsEnv(cmd)
			if err != nil {
				return err
			}
			defer closeEnv()
			items, err := questions.Inbox(cmd.Context(), e, all)
			if err != nil {
				return err
			}
			if asJSON {
				b, err := json.MarshalIndent(items, "", "  ")
				if err != nil {
					return err
				}
				cmd.Println(string(b))
				return nil
			}
			printQuestions(cmd.OutOrStdout(), items, nowOf(e))
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "also the closed questions and those older than retention.questions")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the questions as JSON")
	return cmd
}

func nowOf(e questions.Env) time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// printQuestions writes the inbox in two groups: "Waiting on you" (blocking) and "To review" (defaults).
func printQuestions(w io.Writer, items []questions.Listed, now time.Time) {
	if len(items) == 0 {
		fmt.Fprintln(w, "no open questions")
		return
	}
	for _, blocking := range []bool{true, false} {
		var group []questions.Listed
		for _, it := range items {
			if it.Blocking == blocking {
				group = append(group, it)
			}
		}
		if len(group) == 0 {
			continue
		}
		title := "Waiting on you"
		if !blocking {
			title = "To review"
		}
		fmt.Fprintf(w, "%s (%d)\n", title, len(group))
		for _, it := range group {
			where := it.Run
			url := it.URL
			switch it.Kind {
			case core.QuestionTicket:
				where = fmt.Sprintf("#%d", it.Issue)
			case core.QuestionFlow:
				flowID, plan, _ := questions.FlowOf(it.ID)
				where = flowID + " plan " + plan
				if n, u := questions.FlowPR(it.Question); u != "" {
					url = "pull request " + u
				} else if n > 0 {
					url = fmt.Sprintf("pull request #%d", n)
				}
			}
			if it.Pkg != "" {
				where += " " + string(it.Pkg)
			}
			line := fmt.Sprintf("  %s  %s %s %s, asked %s ago", it.ID, it.Kind, it.Project, where, since(now, it.Asked))
			if it.Closed {
				line += " (closed)"
			}
			fmt.Fprintln(w, line)
			for _, l := range strings.Split(strings.TrimSpace(it.Text), "\n") {
				fmt.Fprintln(w, "      "+l)
			}
			if it.Default != "" {
				fmt.Fprintln(w, "      default: "+it.Default)
			}
			if it.Cause != "" || it.NextStep != "" {
				fmt.Fprintf(w, "      triage: %s; next: %s\n", indent(it.Cause), indent(it.NextStep))
			}
			if url != "" {
				fmt.Fprintln(w, "      "+url)
			}
		}
	}
	fmt.Fprintln(w, "Answer with `wavego answer <id> <text>` (- reads it from standard input); a default with --confirm, or --overrule <text>.")
	for _, it := range items {
		if it.Kind == core.QuestionFlow && !it.Closed {
			fmt.Fprintln(w, "A flow question: `wavego answer <id> skip` skips the plan; `wavego answer <id> retry` (or --confirm) lands it again.")
			break
		}
	}
}

func newAnswerCmd() *cobra.Command {
	var confirm, overrule bool
	cmd := &cobra.Command{
		Use:   "answer <id> [--confirm | --overrule] [<text> | -]",
		Short: "Answer a question by its id; - reads the text from standard input",
		Args:  usageArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			r := core.AnswerRequest{ID: args[0], Verdict: core.AnswerVerdict, By: core.AnsweredByCLI}
			switch {
			case confirm:
				r.Verdict = core.ConfirmVerdict
			case overrule:
				r.Verdict = core.OverruleVerdict
			}
			if len(args) == 2 {
				r.Text = args[1]
				if r.Text == "-" {
					b, err := io.ReadAll(cmd.InOrStdin())
					if err != nil {
						return fmt.Errorf("read the answer from standard input: %w", err)
					}
					r.Text = string(b)
				}
			}
			if confirm && strings.TrimSpace(r.Text) != "" {
				return core.UsageErr(fmt.Errorf("--confirm takes no text; to change the default, use --overrule <text>"))
			}
			e, closeEnv, err := questionsEnv(cmd)
			if err != nil {
				return err
			}
			defer closeEnv()
			res, err := questions.Answer(cmd.Context(), e, r)
			if err != nil {
				return err
			}
			cmd.Println(res.Did)
			return nil
		},
	}
	cmd.Flags().BoolVar(&confirm, "confirm", false, "a default: keep it as the report decided; a flow question: retry the land")
	cmd.Flags().BoolVar(&overrule, "overrule", false, "a default: overrule it with the text; a flow question: skip the plan")
	cmd.MarkFlagsMutuallyExclusive("confirm", "overrule")
	return cmd
}

// indent puts the further lines of a text under its first one.
func indent(s string) string { return strings.ReplaceAll(s, "\n", "\n        ") }
