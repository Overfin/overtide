package adding

import (
	"slices"
	"time"
)

// View is the Adding page: what's in progress, what comes next, and what's
// done, as of the last run.
type View struct {
	LastRun    time.Time `json:"lastRun,omitzero"`
	LastError  string    `json:"lastError,omitempty"`
	InProgress []Title   `json:"inProgress"`
	Next       []NextRow `json:"next"`
	Done       []Title   `json:"done"`
	// Skipped: what the operator skipped, the latest first.
	Skipped []Skipped `json:"skipped"`
	// SeriesAtOnce is how many suggested series may be in progress at once,
	// SeriesInProgress how many are.
	SeriesAtOnce     int `json:"seriesAtOnce"`
	SeriesInProgress int `json:"seriesInProgress"`
}

// View is the page as of the last run: in progress the oldest first, done
// the latest first.
func (service *Service) View() (View, error) {
	titles, err := service.load()
	if err != nil {
		return View{}, err
	}
	service.viewMu.Lock()
	view := View{LastRun: service.lastRun, LastError: service.lastErr, Next: slices.Clone(service.next), SeriesAtOnce: SeriesAtOnce}
	service.viewMu.Unlock()
	view.InProgress, view.Done, view.Skipped = []Title{}, []Title{}, []Skipped{}
	for _, s := range service.skipped() {
		view.Skipped = append(view.Skipped, s)
	}
	slices.SortStableFunc(view.Skipped, func(a, b Skipped) int { return b.At.Compare(a.At) })
	if view.Next == nil {
		view.Next = []NextRow{}
	}
	for _, title := range titles {
		switch title.State {
		case InProgress, NotOut:
			view.InProgress = append(view.InProgress, title)
			if title.State == InProgress && title.Kind == "series" && !title.Wish {
				view.SeriesInProgress++
			}
		default:
			view.Done = append(view.Done, title)
		}
	}
	slices.SortStableFunc(view.InProgress, func(a, b Title) int { return a.AddedAt.Compare(b.AddedAt) })
	slices.SortStableFunc(view.Done, func(a, b Title) int { return b.DoneAt.Compare(a.DoneAt) })
	return view, nil
}
