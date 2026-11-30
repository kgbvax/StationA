package mqtt

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
)

// choiceFile is the operator's per-band antenna choice (band -> port), kept in
// [state_dir] so it survives a restart. Only bands with band_policy.alternates
// ever get an entry.
const choiceFile = "band-choice.json"

// bandChoiceState is /state.band_choice: the choice for the current band, present
// only when that band has alternates.
type bandChoiceState struct {
	Band     string   `json:"band"`
	Options  []string `json:"options"`
	Selected string   `json:"selected"`
}

// loadChoices reads the stored choices. An empty dir, a missing file or a bad file
// is no choice (every band on its default); a bad file is logged.
func loadChoices(dir string) map[string]string {
	if dir == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, choiceFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var m map[string]string
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		slog.Warn("[choice] cannot read the stored band choices; using the band defaults", "dir", dir, "err", err)
		return nil
	}
	return m
}

// saveChoices writes the choices atomically (temp file + rename). An empty dir
// disables persistence (tests).
func saveChoices(dir string, m map[string]string) error {
	if dir == "" {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, choiceFile+".*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, choiceFile)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
