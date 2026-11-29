package app

import "context"

// SearchIndex keeps the text of what was said in the agents' sessions, to
// find the sessions that mention some text. It is a cache: all it holds can
// be read again from the agents' files.
type SearchIndex interface {
	// Files lists the files indexed, by path.
	Files() (map[string]IndexedFile, error)
	// Add keeps what was said, read from f up to f.Pos, and how far f is
	// read. What is said again of an item replaces what was kept of it.
	Add(f IndexedFile, said []Said) error
	// Forget drops what was read from the file at path, as when it was
	// rewritten or removed.
	Forget(path string) error
	// Search finds up to limit sessions that mention text, whatever its
	// case, the latest first: only those of project, by its directory,
	// unless project is "".
	Search(ctx context.Context, text string, limit int, project string) ([]Mention, error)
}

// IndexedFile is how far one of an agent's files is indexed: up to Pos,
// when it was Size bytes, last changed at Mod in Unix nanoseconds. Project
// is the directory of the project its session is in, once known.
type IndexedFile struct {
	Path          string
	Agent, Native string
	Project       string
	Pos           int64
	Size, Mod     int64
}

// Said is the text of one item of a session, said at At in Unix
// milliseconds.
type Said struct {
	Item string
	At   int64
	Text string
}

// Mention is a session that mentions what was looked for: where it last
// did, and how often.
type Mention struct {
	Agent, Native string
	Item          string
	At            int64
	// Before, Match and After are the text around the mention.
	Before, Match, After string
	Matches              int
}
