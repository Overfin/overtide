package adding

import (
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/overfin/overtide/internal/model"
)

// The operator skips a title still to come (the page's Next): Overtide
// doesn't add it, wish or suggestion, until the skip is undone. Overfin
// isn't told.

const skippedKey = "adding.skipped"

// Skipped is a title the operator skipped.
type Skipped struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Kind model.MediaType `json:"kind"`
	Wish bool            `json:"wish"`
	At   time.Time       `json:"at"`
}

// ErrNotNext: the title isn't among those still to come (added since, or
// never listed).
var ErrNotNext = errors.New("this title isn't waiting any more")

// ErrNotSkipped: the title isn't skipped (undone already).
var ErrNotSkipped = errors.New("this title isn't skipped")

// skipMu makes skips and undos take turns; runs read the list without it.
var skipMu sync.Mutex

func (service *Service) skipped() map[string]Skipped {
	out := map[string]Skipped{}
	raw, err := service.inv.Store().Meta(skippedKey)
	if err != nil || raw == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		log.Printf("[adding] the titles skipped are unreadable: %v", err)
	}
	return out
}

func (service *Service) saveSkipped(skipped map[string]Skipped) error {
	encoded, err := json.Marshal(skipped)
	if err != nil {
		return err
	}
	return service.inv.Store().SetMeta(skippedKey, string(encoded))
}

// Skip skips a title still to come, as the page lists it (id), and takes
// it off the list at once.
func (service *Service) Skip(id string) error {
	service.viewMu.Lock()
	i := slices.IndexFunc(service.next, func(row NextRow) bool { return row.ID == id })
	if i < 0 {
		service.viewMu.Unlock()
		return ErrNotNext
	}
	row := service.next[i]
	service.next = slices.Delete(slices.Clone(service.next), i, i+1)
	service.viewMu.Unlock()
	skipMu.Lock()
	defer skipMu.Unlock()
	skipped := service.skipped()
	skipped[id] = Skipped{ID: id, Name: row.Name, Kind: row.Kind, Wish: row.Wish, At: service.now()}
	return service.saveSkipped(skipped)
}

// Unskip undoes a skip: the title comes back in its turn, at the next run.
func (service *Service) Unskip(id string) error {
	skipMu.Lock()
	defer skipMu.Unlock()
	skipped := service.skipped()
	if _, ok := skipped[id]; !ok {
		return ErrNotSkipped
	}
	delete(skipped, id)
	return service.saveSkipped(skipped)
}
