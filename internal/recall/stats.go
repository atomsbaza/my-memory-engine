package recall

import "time"

// DefaultWindowDays is the statistics window.
const DefaultWindowDays = 30

// RecordStats describes how often one record was selected. Injections, Share
// and ByAgent cover the user-prompt rows of the window; LastInjected looks at
// every inject row of the whole log.
type RecordStats struct {
	Injections   int
	Share        float64
	ByAgent      map[string]int
	LastInjected time.Time
}

// Stats summarises the log. Recalls counts the user-prompt rows of the window
// and ScopedShare is the share of them that carried a scope.
type Stats struct {
	Recalls, WindowDays int
	Records             map[string]RecordStats
	ScopedShare         float64
}

// Stats computes the statistics over the last days days (<= 0 means
// DefaultWindowDays). Records holds every id found in any inject row.
func (l *Log) Stats(now time.Time, days int) Stats {
	if days <= 0 {
		days = DefaultWindowDays
	}
	since := now.AddDate(0, 0, -days)
	st := Stats{WindowDays: days, Records: map[string]RecordStats{}}
	scoped := 0
	inRow := map[string]bool{}
	for _, e := range l.Entries {
		counted := e.Event == "user-prompt" && !e.Time.Before(since)
		if counted {
			st.Recalls++
			if e.Scope != "" && e.Scope != "-" {
				scoped++
			}
		}
		clear(inRow)
		for _, id := range e.IDs {
			if id == "" || inRow[id] {
				continue
			}
			inRow[id] = true
			r, ok := st.Records[id]
			if !ok {
				r.ByAgent = map[string]int{}
			}
			if e.Time.After(r.LastInjected) {
				r.LastInjected = e.Time
			}
			if counted {
				r.Injections++
				r.ByAgent[e.Agent]++
			}
			st.Records[id] = r
		}
	}
	if st.Recalls > 0 {
		st.ScopedShare = float64(scoped) / float64(st.Recalls)
		for id, r := range st.Records {
			r.Share = float64(r.Injections) / float64(st.Recalls)
			st.Records[id] = r
		}
	}
	return st
}
