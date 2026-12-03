package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

const DirectNNM = "nnmclub"

type Source struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

var catalog = [...]Source{
	{"librivox", "LibriVox", true},
	{"rutracker", "RuTracker", true},
	{"kinozal", "Kinozal", true},
	{"rutor", "RuTor", true},
	{DirectNNM, "NNM-Club", true},
}
var errSources = errors.New("Укажите для каждого источника, включён ли он.")

// UnmarshalJSON distinguishes an explicit false from an omitted switch.
func (s *Source) UnmarshalJSON(data []byte) error {
	var v struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	if v.Enabled == nil {
		return errSources
	}
	*s = Source{ID: v.ID, Name: v.Name, Enabled: *v.Enabled}
	return nil
}

type Settings struct {
	Sources []Source `json:"sources"`
}
type PublicSettings struct {
	SessionSources []string `json:"session_sources"`
	Sources        []Source `json:"sources"`
}

func (s Settings) Public() PublicSettings {
	return PublicSettings{SessionSources: []string{"rutracker", "kinozal", DirectNNM}, Sources: s.Sources}
}

func (s Settings) canonical() (Settings, error) {
	if len(s.Sources) != len(catalog) {
		return Settings{}, errSources
	}
	enabled := make(map[string]bool, len(s.Sources))
	for _, src := range s.Sources {
		enabled[src.ID] = src.Enabled
	}
	sources := slices.Clone(catalog[:])
	for i := range sources {
		on, ok := enabled[sources[i].ID]
		if !ok {
			return Settings{}, errSources
		}
		sources[i].Enabled = on
	}
	return Settings{Sources: sources}, nil
}

type Preferences struct {
	mu       sync.RWMutex
	path     string
	settings Settings
}

func OpenPreferences(dir string) (*Preferences, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	p := &Preferences{path: filepath.Join(dir, "preferences.json")}
	data, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		p.settings = Settings{Sources: slices.Clone(catalog[:])}
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	var raw Settings
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errSources
	}
	p.settings, err = raw.canonical()
	if err != nil {
		return nil, err
	}
	return p, nil
}
func (p *Preferences) Get() Settings {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return Settings{Sources: slices.Clone(p.settings.Sources)}
}
func (p *Preferences) Save(s Settings) error {
	canonical, err := s.canonical()
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := os.CreateTemp(filepath.Dir(p.path), ".preferences-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(canonical)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), p.path); err != nil {
		return err
	}
	p.settings = canonical
	return nil
}
