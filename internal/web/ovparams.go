package web

import (
	"time"
)

// pluralSteps are the plural forms bucket= also takes, with the singular each stands for.
var pluralSteps = map[string]string{"hours": "hour", "days": "day", "weeks": "week"}

// ovRange is the Overview's validation of its range parameters, shared with saved views: a plural bucket is
// read as its singular (bucket gives the one to keep), from= or to= win over range=, no range at all is the
// last 7 days. An invalid range is a badRequest with the Overview's message.
func ovRange(now time.Time, loc *time.Location, rng, from, to, bucket string) (start, end time.Time, size, rngOut, bucketOut string, err error) {
	if one, ok := pluralSteps[bucket]; ok {
		bucket = one
	}
	if from != "" || to != "" {
		rng = ""
	} else if rng == "" {
		rng = "7d"
	}
	start, end, size, err = resolveRange(now, loc, rng, from, to, bucket)
	if err != nil {
		return time.Time{}, time.Time{}, "", "", "", badRequest{"This range cannot be shown: " + sentence(err.Error())}
	}
	return start, end, size, rng, bucket, nil
}

// checkOverviewParams is the Overview's validation of its parameters for one set given apart from a request
// (a saved view): nil when the Overview would show them, else the badRequest the Overview answers. The query
// is not refused: the Overview shows the problems of a query beside the runs, never a 400.
func checkOverviewParams(query, rng, from, to, bucket string) error {
	return checkOverviewParamsAt(time.Now(), query, rng, from, to, bucket)
}

// checkOverviewParamsAt is checkOverviewParams at the time now, the page's clock.
func checkOverviewParamsAt(now time.Time, _ string, rng, from, to, bucket string) error {
	_, _, _, _, _, err := ovRange(now, time.Local, rng, from, to, bucket)
	return err
}
