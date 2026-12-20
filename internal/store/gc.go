package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// GC applies the retention rules of SPEC §10 and returns the ids of the runs whose folders it removed (or,
// with dryRun, would remove). A run's folder goes when the run is finished (it has a run.finished or a run.cancelled and is not
// the active run) and either: it was read and ended ReadDays ago; it was read and its pull request is merged;
// or nobody read it and it ended UnreadDays ago. An unfinished run is never removed. Before a folder goes, the
// run's history line is written again with its read mark, so the history keeps it.
//
// Before that, GC asks Options.Merged whether the open pull request of each finished run is merged, at most
// once a day per pull request (prChecksFile keeps when it last asked) and never for a repository that has no
// remote (Options.HasRemote). A merged one is written into the run's history line (Outcome.PRMerged). A dry
// run asks but writes nothing.
//
// With Options.Transcripts "read", GC also removes the session files of every ended run that was read
// (Options.PurgeTranscripts); core.ErrNotImplemented from it means there is nothing to do.
func (s *Store) GC(now time.Time, dryRun bool) ([]string, error) {
	runs, err := s.selected(core.RunFilter{})
	if err != nil {
		return nil, fmt.Errorf("gc: %w", err)
	}
	readAge := time.Duration(s.opt.ReadDays) * 24 * time.Hour
	unreadAge := time.Duration(s.opt.UnreadDays) * 24 * time.Hour
	s.lookUpPRs(runs, now, dryRun)
	var out []string
	for _, r := range runs {
		if r.dir == "" || !finished(r.Status) || r.Ended.IsZero() {
			continue
		}
		if activeID(r.Repo, r.Prefix) == r.ID {
			continue
		}
		if r.Read && !dryRun {
			s.purgeTranscripts(r.ID)
		}
		age := now.Sub(r.Ended)
		remove := false
		switch {
		case r.Read && age >= readAge:
			remove = true
		case r.Read && r.Outcome.PRMerged:
			remove = true
		case !r.Read && age >= unreadAge:
			remove = true
		}
		if !remove {
			continue
		}
		out = append(out, r.ID)
		if dryRun {
			continue
		}
		if err := s.appendHistory(r.HistoryLine); err != nil {
			return out, fmt.Errorf("gc: keep the history of %s: %w; its folder stays", r.ID, err)
		}
		if err := os.RemoveAll(r.dir); err != nil {
			return out, fmt.Errorf("gc: remove %s: %w", r.dir, err)
		}
	}
	sort.Strings(out)
	return out, nil
}

// purgeTranscripts removes the session files of a read run when purge.transcripts is "read" and the run has
// ended; a run still going is left alone.
func (s *Store) purgeTranscripts(id string) {
	if s.opt.Transcripts != "read" || s.opt.PurgeTranscripts == nil {
		return
	}
	r, err := s.openRun(id)
	if err != nil {
		s.opt.Logger.Warn("open a run to purge its transcripts failed", "run", id, "err", err)
		return
	}
	st, err := r.State()
	if err != nil {
		s.opt.Logger.Warn("read a run to purge its transcripts failed", "run", id, "err", err)
		return
	}
	if !finished(st.Status) {
		return
	}
	if _, _, err := s.opt.PurgeTranscripts(r, st); err != nil && !errors.Is(err, core.ErrNotImplemented) {
		s.opt.Logger.Warn("purge the transcripts of a run failed", "run", id, "err", err)
	}
}

// finished reports whether a run status is one a run ends with: a run.finished's, or cancelled.
func finished(status string) bool {
	switch status {
	case core.RunFinished, core.RunStopped, core.RunInterrupted, core.RunCancelled:
		return true
	}
	return false
}

// prChecksFile keeps, per pull request url, when gc last asked whether it is merged.
const prChecksFile = "pr-checks.json"

// prCheckEvery is how often gc may ask about one open pull request.
const prCheckEvery = 24 * time.Hour

// lookUpPRs asks whether the open pull requests of the finished runs are merged, and records the merged ones
// in runs and, unless dryRun, in the history.
func (s *Store) lookUpPRs(runs []entry, now time.Time, dryRun bool) {
	if s.opt.Merged == nil {
		return
	}
	checks := s.readPRChecks()
	answers := map[string]bool{} // what this call learned, by url: runs may share a pull request
	asked := false
	for i := range runs {
		r := &runs[i]
		url := r.Outcome.PRURL
		if url == "" || r.Outcome.PRMerged || !finished(r.Status) || r.Ended.IsZero() {
			continue
		}
		merged, known := answers[url]
		if !known {
			if last, ok := checks[url]; ok && now.Sub(last) < prCheckEvery && !now.Before(last) {
				continue
			}
			if s.opt.HasRemote != nil && !s.opt.HasRemote(r.Repo) {
				continue
			}
			checks[url] = now.UTC()
			asked = true
			merged = s.merged(r.Repo, url)
			answers[url] = merged
		}
		if !merged {
			continue
		}
		r.Outcome.PRMerged = true
		if dryRun {
			continue
		}
		if err := s.appendHistory(r.HistoryLine); err != nil {
			s.opt.Logger.Warn("gc: record a merged pull request failed", "run", r.ID, "err", err)
		}
	}
	if asked && !dryRun {
		if err := s.writePRChecks(checks); err != nil {
			s.opt.Logger.Warn("gc: write "+prChecksFile+" failed; the pull requests are asked about again", "err", err)
		}
	}
}

func (s *Store) readPRChecks() map[string]time.Time {
	m := map[string]time.Time{}
	b, err := os.ReadFile(filepath.Join(s.home, prChecksFile))
	if err != nil {
		return m
	}
	if json.Unmarshal(b, &m) != nil {
		s.opt.Logger.Warn(prChecksFile + " does not decode; asking about every open pull request again")
		return map[string]time.Time{}
	}
	return m
}

func (s *Store) writePRChecks(m map[string]time.Time) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return s.replaceFile(filepath.Join(s.home, prChecksFile), append(b, '\n'))
}

func (s *Store) merged(repo, url string) bool {
	if s.opt.Merged == nil || url == "" {
		return false
	}
	ok, err := s.opt.Merged(repo, url)
	if err != nil {
		s.opt.Logger.Warn("gc: could not tell whether a pull request is merged; keeping the run", "url", url, "err", err)
		return false
	}
	return ok
}
