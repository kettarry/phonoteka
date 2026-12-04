package source

import (
	"compress/gzip"
	_ "embed"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/kettarry/phonoteka/internal/model"
)

// The release index contains only a topic ID and its first-post illustration.
//
//go:embed rutracker-covers.tsv.gz
var ruTrackerCovers string

var ruTrackerCoverRows = sync.OnceValue(func() []string {
	r, err := gzip.NewReader(strings.NewReader(ruTrackerCovers))
	if err != nil {
		return nil
	}
	defer r.Close()
	var index strings.Builder
	if _, err := io.Copy(&index, r); err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(index.String(), "\n"), "\n")
})

func archivedRuTrackerCover(id string) string {
	rows := ruTrackerCoverRows()
	prefix := id + "\t"
	i := sort.SearchStrings(rows, prefix)
	if i < len(rows) {
		if raw, ok := strings.CutPrefix(rows[i], prefix); ok {
			return model.PublicCoverURL("rutracker", raw)
		}
	}
	return ""
}
