package control

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

// The owner's one setting: the name the sidebar wears beside the avatar.
// It lives in its own file beside the config, because the config's writers
// rebuild it from scratch and a label must survive them. It is a label, not
// a secret: it never leaves the machine and no sandbox ever sees it.

type accountFile struct {
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
}

func (s *Server) accountPath() string {
	return filepath.Join(s.dir, "account.yaml")
}

// readAccount answers with the stored name, or the empty one when nobody
// has set it: the file being absent is the default, not an error.
func (s *Server) readAccount() accountFile {
	var a accountFile
	data, err := os.ReadFile(s.accountPath())
	if err != nil {
		return a
	}
	if err := yaml.Unmarshal(data, &a); err != nil {
		return accountFile{}
	}
	return a
}

func (s *Server) writeAccount(a accountFile) error {
	data, err := yaml.Marshal(a)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.accountPath(), data)
}

// accountGet answers GET /api/account with the name the sidebar wears.
func (s *Server) accountGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"name": s.readAccount().Name})
}

// accountSet stores the owner's name. A name is a label: at most 60
// characters, and nothing else about it is interpreted.
func (s *Server) accountSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if len(name) > 60 {
		writeError(w, http.StatusBadRequest, errors.New("a name is at most 60 characters"))
		return
	}
	if err := s.writeAccount(accountFile{Name: name}); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordSettings("account")
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}
