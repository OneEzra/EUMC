package main

import (
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---- settings (stored only on this PC, never in the repo) ----

type Settings struct {
	Mode         string `json:"mode"` // "demo" or "blueiris"
	BlueIrisURL  string `json:"blueIrisUrl"`
	BlueIrisUser string `json:"blueIrisUser"`
	BlueIrisPass string `json:"blueIrisPass,omitempty"`
	// NoPass comes from the Settings page only ("this Blue Iris user has no password"); never saved.
	NoPass        bool   `json:"noPass,omitempty"`
	ExportRoot    string `json:"exportRoot"`
	RetentionDays int    `json:"retentionDays"`
	// Extra time kept around a motion alert when someone taps it to capture a moment.
	PadBeforeSec int `json:"padBeforeSec"`
	PadAfterSec  int `json:"padAfterSec"`
}

// customLabel returns a moment's label if someone typed one, or "" for no label. Older
// versions stored made-up labels ("Moment 3", "Moment D", "Motion at 12:41:20 PM"); those
// count as no label, since moments are now shown by number with their times.
func customLabel(l string) string {
	l = strings.TrimSpace(l)
	if defaultLabelRe.MatchString(l) {
		return ""
	}
	return l
}

var defaultLabelRe = regexp.MustCompile(`^(Moment \w+|Motion at \d{1,2}:\d{2}(:\d{2})? ?[AP]M)$`)

// Defaults for the motion-alert padding: a little before the motion starts, more after it stops.
const defaultPadBefore, defaultPadAfter = 5, 10

func (s *Settings) fillDefaults() {
	if s.RetentionDays <= 0 {
		s.RetentionDays = 90
	}
	if s.ExportRoot == "" {
		s.ExportRoot = defaultExportRoot()
	}
	if s.PadBeforeSec <= 0 || s.PadBeforeSec > 60 {
		s.PadBeforeSec = defaultPadBefore
	}
	if s.PadAfterSec <= 0 || s.PadAfterSec > 120 {
		s.PadAfterSec = defaultPadAfter
	}
}

func configDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "VideoSecurityLookup")
}

func defaultExportRoot() string {
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(`D:\`); err == nil {
			return `D:\Camera Exports`
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Documents", "Camera Exports")
}

func loadSettings() Settings {
	s := Settings{Mode: "demo", BlueIrisURL: "http://127.0.0.1:81", BlueIrisUser: "vsl", ExportRoot: defaultExportRoot(), RetentionDays: 90}
	if b, err := os.ReadFile(filepath.Join(configDir(), "settings.json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	s.fillDefaults()
	return s
}

func saveSettings(s Settings) error {
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(filepath.Join(configDir(), "settings.json"), b, 0o600)
}

// ---- incidents ----

type Level string

const (
	LevelChecking Level = "checking" // Just checking
	LevelHappened Level = "happened" // Something happened
	LevelOfficial Level = "official" // Official
)

func (l Level) Label() string {
	switch l {
	case LevelHappened:
		return "Something happened"
	case LevelOfficial:
		return "Official"
	}
	return "Just checking"
}

type Moment struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Start    int64    `json:"start"`
	End      int64    `json:"end"`
	Cameras  []string `json:"cameras"`
	Exported bool     `json:"exported"`
	Files    []string `json:"files,omitempty"` // relative to the incident folder
}

type Note struct {
	ID     string `json:"id"`
	Time   int64  `json:"time"`
	Camera string `json:"camera"`
	Text   string `json:"text"`
}

type Incident struct {
	ID           string   `json:"id"`
	Created      int64    `json:"created"`
	Name         string   `json:"name"`
	Reason       string   `json:"reason"`
	Level        Level    `json:"level"`
	Moments      []Moment `json:"moments"`
	Notes        []Note   `json:"notes"`
	Folder       string   `json:"folder,omitempty"` // absolute path, set on first export
	LastExport   int64    `json:"lastExport,omitempty"`
	DeleteAfter  int64    `json:"deleteAfter,omitempty"`
	Keep         bool     `json:"keep"`
	KeepReviewAt int64    `json:"keepReviewAt,omitempty"`
	VideoRemoved bool     `json:"videoRemoved"`
	CopiedTo     []string `json:"copiedTo,omitempty"`
}

type Store struct {
	mu        sync.Mutex
	root      string
	incidents []*Incident
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func openStore(root string) (*Store, error) {
	s := &Store{root: root}
	if err := os.MkdirAll(filepath.Join(root, ".vsl"), 0o755); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(s.dbPath())
	if err == nil {
		if err := json.Unmarshal(b, &s.incidents); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Store) dbPath() string  { return filepath.Join(s.root, ".vsl", "incidents.json") }
func (s *Store) logPath() string { return filepath.Join(s.root, "lookup-log.csv") }

// saveLocked writes atomically (temp file + rename). Caller holds s.mu.
func (s *Store) saveLocked() error {
	b, _ := json.MarshalIndent(s.incidents, "", "  ")
	tmp := s.dbPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.dbPath())
}

func (s *Store) List() []Incident {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Incident, len(s.incidents))
	for i, in := range s.incidents {
		out[i] = *in
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

func (s *Store) Get(id string) (Incident, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, in := range s.incidents {
		if in.ID == id {
			return *in, true
		}
	}
	return Incident{}, false
}

// Update applies fn to the incident and saves.
func (s *Store) Update(id string, fn func(*Incident) error) (Incident, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, in := range s.incidents {
		if in.ID == id {
			if err := fn(in); err != nil {
				return *in, err
			}
			return *in, s.saveLocked()
		}
	}
	return Incident{}, errors.New("incident not found")
}

func (s *Store) Create(in Incident) (Incident, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in.ID = newID()
	in.Created = time.Now().UnixMilli()
	if in.Moments == nil {
		in.Moments = []Moment{}
	}
	if in.Notes == nil {
		in.Notes = []Note{}
	}
	s.incidents = append(s.incidents, &in)
	return in, s.saveLocked()
}

// ---- add-only activity log ----

var logHeader = []string{"time", "action", "name", "reason", "level", "incident", "detail"}

// Log appends one row. The file is only ever appended to, never rewritten.
func (s *Store) Log(action string, in *Incident, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, statErr := os.Stat(s.logPath())
	f, err := os.OpenFile(s.logPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if errors.Is(statErr, os.ErrNotExist) {
		_ = w.Write(logHeader)
	}
	row := []string{time.Now().Format("2006-01-02 15:04:05 MST"), action, "", "", "", "", detail}
	if in != nil {
		row[2], row[3], row[4], row[5] = in.Name, in.Reason, in.Level.Label(), in.ID
	}
	_ = w.Write(row)
	w.Flush()
}

// LogRows returns log rows for one incident (or all when id is empty).
func (s *Store) LogRows(id string) [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.logPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	rows, _ := r.ReadAll()
	var out [][]string
	for i, row := range rows {
		if i == 0 || len(row) < 7 {
			continue
		}
		if id == "" || row[5] == id {
			out = append(out, row)
		}
	}
	return out
}

func (s *Store) RecentNames() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, in := range s.List() {
		k := strings.ToLower(strings.TrimSpace(in.Name))
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, in.Name)
		if len(out) == 8 {
			break
		}
	}
	return out
}
