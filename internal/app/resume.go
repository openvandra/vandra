package app

// Resumable is an Agent whose sessions can be gone on with in its own
// terminal interface.
type Resumable interface {
	// Resume is the command, with "{id}" for a session's native id.
	Resume() string
}

func (a *App) resume(id string) string {
	if r, ok := as[Resumable](a.agent(id)); ok {
		return r.Resume()
	}
	return ""
}
