package control

import (
	"bytes"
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

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Sets: named groups of secrets and variables (e.g. "homelab"), so a
// harness can be given several at once. A set is only a picking aid of
// the Control Center: choosing it in a harness adds each of its members to
// the harness one by one, exactly as if they had been chosen singly. The
// harness never names a set, so every grant stays spelled out in it and in
// hcc explain, and changing a set later grants nothing to a harness that
// already exists. Sets belong to harnesses, never to a runner: a runner
// gets a secret only when a harness that names it starts there.

// MaxSets bounds the sets kept, MaxSetMembers the members of one.
const (
	MaxSets       = 100
	MaxSetMembers = 200
)

// setNameRe is the name of a set: like a secret's.
var setNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Set is one set: names of stored secrets (of either kind) and of
// variables.
type Set struct {
	Name      string    `yaml:"name" json:"name"`
	Secrets   []string  `yaml:"secrets,omitempty" json:"secrets"`
	Variables []string  `yaml:"variables,omitempty" json:"variables"`
	Updated   time.Time `yaml:"updated" json:"updated"`
}

type setsFile struct {
	Sets []Set `yaml:"sets"`
}

func (s *Server) setsPath() string {
	return filepath.Join(filepath.Dir(s.cfgPath), "sets.yaml")
}

func (s *Server) loadSets() ([]Set, error) {
	data, err := os.ReadFile(s.setsPath())
	if errors.Is(err, os.ErrNotExist) {
		return []Set{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f setsFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", s.setsPath(), err)
	}
	if f.Sets == nil {
		f.Sets = []Set{}
	}
	for i := range f.Sets {
		f.Sets[i].normalize()
	}
	return f.Sets, nil
}

// normalize gives the JSON empty lists instead of null.
func (st *Set) normalize() {
	if st.Secrets == nil {
		st.Secrets = []string{}
	}
	if st.Variables == nil {
		st.Variables = []string{}
	}
}

// checkSet checks a set's name and members. A member need not exist (yet):
// the harness form says which ones are missing, as it does for a harness
// that names one.
func checkSet(st Set) error {
	if !setNameRe.MatchString(st.Name) {
		return errors.New("a set's name is lower-case letters, digits and dashes, at most 63, e.g. homelab")
	}
	if len(st.Secrets)+len(st.Variables) == 0 {
		return errors.New("a set needs at least one secret or variable")
	}
	if len(st.Secrets)+len(st.Variables) > MaxSetMembers {
		return fmt.Errorf("a set has at most %d members", MaxSetMembers)
	}
	for _, n := range st.Secrets {
		if !setNameRe.MatchString(n) {
			return fmt.Errorf("%q is not the name of a secret", n)
		}
	}
	for _, n := range st.Variables {
		if err := spec.CheckEnvName(n); err != nil {
			return fmt.Errorf("variable %q: %w", n, err)
		}
	}
	return nil
}

func (s *Server) setsGet(w http.ResponseWriter, _ *http.Request) {
	s.modelsMu.Lock()
	sets, err := s.loadSets()
	s.modelsMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sets": sets})
}

type setChange struct {
	Secrets   []string `json:"secrets"`
	Variables []string `json:"variables"`
}

func (s *Server) setPut(w http.ResponseWriter, r *http.Request) {
	var req setChange
	if !readJSON(w, r, &req) {
		return
	}
	st := Set{Name: r.PathValue("name"), Secrets: dedupSorted(req.Secrets), Variables: dedupSorted(req.Variables),
		Updated: time.Now().UTC().Truncate(time.Second)}
	if err := checkSet(st); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	st.normalize()
	s.modelsMu.Lock()
	defer s.modelsMu.Unlock()
	sets, err := s.loadSets()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if i := slices.IndexFunc(sets, func(x Set) bool { return x.Name == st.Name }); i >= 0 {
		sets[i] = st
	} else {
		if len(sets) >= MaxSets {
			writeError(w, http.StatusBadRequest, fmt.Errorf("at most %d sets", MaxSets))
			return
		}
		sets = append(sets, st)
	}
	slices.SortFunc(sets, func(a, b Set) int { return strings.Compare(a.Name, b.Name) })
	if err := s.saveSets(sets); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) setDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.modelsMu.Lock()
	defer s.modelsMu.Unlock()
	sets, err := s.loadSets()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	i := slices.IndexFunc(sets, func(x Set) bool { return x.Name == name })
	if i < 0 {
		writeError(w, http.StatusNotFound, errNotFound("no set called "+name))
		return
	}
	if err := s.saveSets(slices.Delete(sets, i, i+1)); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"set": name})
}

func (s *Server) saveSets(sets []Set) error {
	data, err := yaml.Marshal(setsFile{Sets: sets})
	if err != nil {
		return err
	}
	return writeFileAtomic(s.setsPath(), data)
}

// dedupSorted returns the names trimmed, without blanks or repeats, sorted.
func dedupSorted(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
