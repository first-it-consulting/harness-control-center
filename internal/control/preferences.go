package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	// The embedded zone database: a preference for a time zone is checked
	// with time.LoadLocation, and without this the check only works where
	// the system happens to keep /usr/share/zoneinfo (never on Windows).
	_ "time/tzdata"

	"go.yaml.in/yaml/v4"
)

// The owner's display preferences: how times, dates, numbers and lists are
// written on every page, on every face signed in to this Control Center.
// They live in their own file beside the account name, for the same reason:
// the config's writers rebuild it from scratch and a preference must
// survive them. They are not a secret and never reach a sandbox.
//
// Every value is an enum or an allowlisted zone name; an unknown field or a
// value outside its list is refused, so the file can never hold something
// the pages do not know how to read.

// Preferences is the stored document. An empty field means "not chosen":
// Effective fills it with the default the pages wear until it is set.
type Preferences struct {
	TimeFormat    string        `yaml:"timeFormat,omitempty" json:"timeFormat,omitempty"`     // "", "auto", "24h", "12h"
	DateFormat    string        `yaml:"dateFormat,omitempty" json:"dateFormat,omitempty"`     // "", "auto", "dmy", "iso", "mdy"
	TimeZone      string        `yaml:"timeZone,omitempty" json:"timeZone,omitempty"`         // "", "browser", "UTC", or an IANA name
	NumberFormat  string        `yaml:"numberFormat,omitempty" json:"numberFormat,omitempty"` // "", "auto", "en", "de"
	TimesInLists  string        `yaml:"timesInLists,omitempty" json:"timesInLists,omitempty"` // "", "relative", "exact"
	Theme         string        `yaml:"theme,omitempty" json:"theme,omitempty"`               // "", "system", "light", "dark"
	RowsPerPage   int           `yaml:"rowsPerPage,omitempty" json:"rowsPerPage,omitempty"`   // 0, 10, 25, 50 or 100
	StartPage     string        `yaml:"startPage,omitempty" json:"startPage,omitempty"`       // "", "home", "agents", "runs", "dashboard"
	Notifications Notifications `yaml:"notifications,omitempty" json:"notifications,omitempty"`
}

// Notifications is the desktop-notice choice: off until turned on, and then
// only for the events the owner picked. The browser asks its own permission
// question when the switch is turned on; this document never carries one.
type Notifications struct {
	Enabled bool     `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Events  []string `yaml:"events,omitempty" json:"events"` // "needs_you", "run_failed", "run_finished"
}

// The defaults Effective answers with: what every page wears until the
// owner chooses otherwise. Rows per page keeps the 25 the lists have always
// worn; the theme follows the system, the way a new page should.
const (
	defRowsPerPage = 25
	defStartPage   = "home"
	defTheme       = "system"
	defTimeZone    = "browser"
)

var (
	timeFormats    = []string{"auto", "24h", "12h"}
	dateFormats    = []string{"auto", "dmy", "iso", "mdy"}
	numberFormats  = []string{"auto", "en", "de"}
	timesInLists   = []string{"relative", "exact"}
	themes         = []string{"system", "light", "dark"}
	startPages     = []string{"home", "agents", "runs", "dashboard"}
	rowsPerChoices = []int{10, 25, 50, 100}
	notifyEvents   = []string{"needs_you", "run_failed", "run_finished"}

	// zoneRE is the shape an IANA name may have: letters, digits and the
	// three punctuation marks the database uses, in slash-separated parts.
	// The check is an allowlist before time.LoadLocation ever sees the
	// name, so a fuzzed document cannot steer the lookup anywhere.
	zoneRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_-]*(/[A-Za-z0-9][A-Za-z0-9+_-]*)*$`)
)

// Effective answers with the document as the pages read it: every empty
// field filled with its default. The answer is always a complete, valid
// Preferences.
func (p Preferences) Effective() Preferences {
	if p.TimeFormat == "" {
		p.TimeFormat = "auto"
	}
	if p.DateFormat == "" {
		p.DateFormat = "auto"
	}
	if p.TimeZone == "" {
		p.TimeZone = defTimeZone
	}
	if p.NumberFormat == "" {
		p.NumberFormat = "auto"
	}
	if p.TimesInLists == "" {
		p.TimesInLists = "relative"
	}
	if p.Theme == "" {
		p.Theme = defTheme
	}
	if p.RowsPerPage == 0 {
		p.RowsPerPage = defRowsPerPage
	}
	if p.StartPage == "" {
		p.StartPage = defStartPage
	}
	if p.Notifications.Events == nil {
		p.Notifications.Events = []string{}
	}
	return p
}

// validate refuses anything the pages could not read: a field outside its
// list, a zone name that is too long, oddly shaped or unknown to the zone
// database, a row count that is not one of the choices, a notice event that
// is not one of the three. An empty field is the default, not an error.
func (p Preferences) validate() error {
	if p.TimeFormat != "" && !slices.Contains(timeFormats, p.TimeFormat) {
		return errString("the time format is one of: automatic, 24-hour, 12-hour")
	}
	if p.DateFormat != "" && !slices.Contains(dateFormats, p.DateFormat) {
		return errString("the date format is one of: automatic, 19.12.2026, 2026-12-19, Dec 19, 2026")
	}
	if err := p.validateZone(); err != nil {
		return err
	}
	if p.NumberFormat != "" && !slices.Contains(numberFormats, p.NumberFormat) {
		return errString("the number format is one of: automatic, 1,234.5, 1.234,5")
	}
	if p.TimesInLists != "" && !slices.Contains(timesInLists, p.TimesInLists) {
		return errString("times in lists are either relative or exact")
	}
	if p.Theme != "" && !slices.Contains(themes, p.Theme) {
		return errString("the theme is one of: follow system, light, dark")
	}
	if p.RowsPerPage != 0 && !slices.Contains(rowsPerChoices, p.RowsPerPage) {
		return errString("rows per page are 10, 25, 50 or 100")
	}
	if p.StartPage != "" && !slices.Contains(startPages, p.StartPage) {
		return errString("the start page is one of: Home, Agents, Runs, Dashboard")
	}
	for _, e := range p.Notifications.Events {
		if !slices.Contains(notifyEvents, e) {
			return errString("a notice is one of: an agent needs you, a run fails, a run finishes")
		}
	}
	return nil
}

// validateZone checks the time zone: "browser" and the empty value are the
// defaults, "UTC" is always known, and anything else must be a plausible
// IANA name of a sane length that the zone database actually holds.
func (p Preferences) validateZone() error {
	if p.TimeZone == "" || p.TimeZone == "browser" || p.TimeZone == "UTC" {
		return nil
	}
	if len(p.TimeZone) > 64 || !zoneRE.MatchString(p.TimeZone) {
		return errString("that is not a time zone")
	}
	if _, err := time.LoadLocation(p.TimeZone); err != nil {
		return errString("that is not a time zone: " + p.TimeZone)
	}
	return nil
}

// prefsPut is the PUT body: the revision the writer last read, and the
// preferences to store. The revision is a pointer so a body without one is
// refused instead of counted as the first write.
type prefsPut struct {
	Rev *int `json:"rev"`
	Preferences
}

// prefsOut is the GET and the stored answer: the revision and the effective
// document, flat in one object.
type prefsOut struct {
	Rev int `json:"rev"`
	Preferences
}

// decodePreferences is the strict decoder the PUT endpoint and the fuzz
// target share: one JSON document carrying the rev and the preferences, no
// unknown fields at any depth, no trailing data, every value inside its
// list. It answers with the document as it would be stored (empty fields
// stay empty; Effective fills them at read time).
func decodePreferences(data []byte) (prefsPut, error) {
	var p prefsPut
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return prefsPut{}, fmt.Errorf("invalid preferences: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return prefsPut{}, errors.New("invalid preferences: trailing data")
	}
	if p.Rev == nil {
		return prefsPut{}, errString("the preferences must carry the rev the last read answered")
	}
	if err := p.validate(); err != nil {
		return prefsPut{}, err
	}
	return p, nil
}

// prefsFile is the file on disk: the revision counter and the document.
// The revision lives beside the document, not inside it, so the document
// stays exactly what the pages read.
type prefsFile struct {
	Rev   int         `yaml:"rev,omitempty"`
	Prefs Preferences `yaml:"prefs,omitempty"`
}

func (s *Server) preferencesPath() string {
	return filepath.Join(s.dir, "preferences.yaml")
}

// readPreferences answers with the stored document and its revision, or
// the empty document and 0 when nobody has set it: the file being absent
// is the default, not an error, and a file that cannot be read is the
// default too (the pages then wear the defaults and the next save replaces
// the file).
func (s *Server) readPreferences() (Preferences, int) {
	var f prefsFile
	data, err := os.ReadFile(s.preferencesPath())
	if err != nil {
		return Preferences{}, 0
	}
	if err := yaml.Unmarshal(data, &f); err != nil {
		return Preferences{}, 0
	}
	return f.Prefs, f.Rev
}

func (s *Server) writePreferences(p Preferences, rev int) error {
	data, err := yaml.Marshal(prefsFile{Rev: rev, Prefs: p})
	if err != nil {
		return err
	}
	return writeFileAtomic(s.preferencesPath(), data)
}

// preferencesGet answers GET /api/preferences with the effective document:
// every field filled, so a page never has to know the defaults, and the
// revision a later PUT must carry.
func (s *Server) preferencesGet(w http.ResponseWriter, _ *http.Request) {
	p, rev := s.readPreferences()
	writeJSON(w, http.StatusOK, prefsOut{Rev: rev, Preferences: p.Effective()})
}

// preferencesSet stores the owner's preferences. The body is one JSON
// document with the rev the last read answered and the fields to store;
// unknown fields, values outside their lists and unknown zones are refused
// with 400, and a rev that is not the stored one is refused with 409 - the
// document was replaced whole, so a field the body leaves out goes back to
// its default, and a tab holding an old copy must not store over a change
// another tab made.
func (s *Server) preferencesSet(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, errString("expected application/json"))
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSONBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	put, err := decodePreferences(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.prefsMu.Lock()
	defer s.prefsMu.Unlock()
	_, rev := s.readPreferences()
	if *put.Rev != rev {
		writeError(w, http.StatusConflict, errString("the preferences changed since you read them; read them again and repeat your change"))
		return
	}
	next := rev + 1
	if err := s.writePreferences(put.Preferences, next); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordSettings("preferences")
	writeJSON(w, http.StatusOK, prefsOut{Rev: next, Preferences: put.Effective()})
}
