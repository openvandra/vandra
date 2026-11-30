package app

import (
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	projects = "projects"
	// projectCount keeps the number of rows in projects, in its row
	// projectCountID, so the limit holds without reading the collection.
	projectCount   = "project-count"
	projectCountID = "n"
	maxProjects    = 200
	// maxProjectPath is the longest id a row may have.
	maxProjectPath = 256
	// maxPath bounds the paths clients send.
	maxPath = 4 << 10
)

// cleanAbs reports whether path is absolute and clean on the Node's machine.
func cleanAbs(path string) bool {
	return path != "" && len(path) <= maxPath && utf8.ValidString(path) && filepath.IsAbs(path) && filepath.Clean(path) == path
}

func (a *App) addProject(tx state.Tx, m *apppb.AddProject) error {
	return a.changeProject(tx, m.GetPath(), false)
}

func (a *App) removeProject(tx state.Tx, m *apppb.RemoveProject) error {
	return a.changeProject(tx, m.GetPath(), true)
}

// changeProject writes the project and places its sessions again, as a
// worktree may be a project of its own or no longer.
func (a *App) changeProject(tx state.Tx, path string, hidden bool) error {
	key, err := writeProject(tx, path, hidden)
	if err != nil {
		return err
	}
	a.noteProject(key, hidden)
	a.pokeProjects()
	return nil
}

// writeProject writes the project at path, returning its row's key.
func writeProject(tx state.Tx, path string, hidden bool) (string, error) {
	if !cleanAbs(path) {
		return "", invalid("path must be an absolute, clean path")
	}
	if !hidden {
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			return "", invalid("path must be an existing directory")
		}
	}
	path = projectKey(path, hidden)
	if len(path) > maxProjectPath {
		return "", invalid("a project's path must be at most 256 bytes")
	}
	old, exists, err := tx.Get(projects, path)
	if err != nil {
		return "", err
	}
	if !exists {
		n, err := countProjects(tx)
		if err != nil {
			return "", err
		}
		if n >= maxProjects {
			return "", &state.Rejection{Code: "limit", Message: "a Node keeps at most 200 projects"}
		}
		if err := setProjectCount(tx, n+1); err != nil {
			return "", err
		}
	}
	// Its place in the list stays.
	kept := &apppb.Project{}
	if exists {
		if err := proto.Unmarshal(old, kept); err != nil {
			return "", err
		}
	}
	b, err := proto.Marshal(&apppb.Project{Path: path, AddedMs: time.Now().UnixMilli(), Hidden: hidden, Rank: kept.GetRank()})
	if err != nil {
		return "", err
	}
	return path, tx.Put(projects, path, b)
}

// projectKey is the row of the project at path: added, its links
// resolved, as agents record where they ran; removed, as listed, as a
// link made since may lead elsewhere.
func projectKey(path string, hidden bool) string {
	if hidden {
		return path
	}
	return realDir(path)
}

func countProjects(tx state.Tx) (int, error) {
	b, ok, err := tx.Get(projectCount, projectCountID)
	if err != nil || !ok {
		return 0, err
	}
	return strconv.Atoi(string(b))
}

func setProjectCount(tx state.Tx, n int) error {
	return tx.Put(projectCount, projectCountID, []byte(strconv.Itoa(n)))
}
