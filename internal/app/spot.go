package app

import (
	"context"
	"sync"
	"time"
)

// A spot is what the file system says of a directory sessions, history and
// usage are placed by. It is read before a state transaction, never in
// one: macOS holds an open() under a folder it protects, such as Desktop,
// until someone answers a prompt on the machine's screen, and a
// transaction waiting on that holds every write on the Node.
type spot struct {
	dir string
	// real is dir with its symbolic links resolved.
	real string
	// checkout is the main checkout of the worktree dir is, if it is one,
	// before what the Node's projects say of it.
	checkout string
	// branch is the branch of that worktree.
	branch string
	exists bool
	// checkoutExists says whether checkout is still there.
	checkoutExists bool
}

// lookAt reads dir's spot from the file system.
func lookAt(dir string) spot {
	s := spot{dir: dir, real: realDir(dir), checkout: worktreeCheckout(dir), exists: dirExists(dir)}
	if s.checkout != "" {
		s.branch = branchOf(dir)
		s.checkoutExists = dirExists(s.checkout)
	}
	return s
}

const (
	// lookTimeout bounds how long publishing waits for spots; what it
	// publishes goes without those still being read.
	lookTimeout = 2 * time.Second
	// maxLooking bounds the directories being read at once, stuck ones
	// included.
	maxLooking = 1024
)

// looker reads spots off the path of the loops that publish them: a
// directory the file system holds up delays a publication by at most
// lookTimeout, and is read again only once its last read returns.
type looker struct {
	mu      sync.Mutex
	reading map[string]struct{}
}

// look reads the spots of dirs at once, and returns those read within
// lookTimeout. A directory still being read from before is left out.
func (l *looker) look(ctx context.Context, dirs []string) map[string]spot {
	type read struct {
		dir string
		s   spot
	}
	done := make(chan read, len(dirs))
	waiting := 0
	l.mu.Lock()
	if l.reading == nil {
		l.reading = map[string]struct{}{}
	}
	for _, dir := range dirs {
		if _, ok := l.reading[dir]; ok || len(l.reading) >= maxLooking {
			continue
		}
		l.reading[dir] = struct{}{}
		waiting++
		go func() {
			s := lookAt(dir)
			l.mu.Lock()
			delete(l.reading, dir)
			l.mu.Unlock()
			done <- read{dir, s}
		}()
	}
	l.mu.Unlock()
	found := make(map[string]spot, waiting)
	timeout := time.NewTimer(lookTimeout)
	defer timeout.Stop()
	for ; waiting > 0; waiting-- {
		select {
		case r := <-done:
			found[r.dir] = r.s
		case <-timeout.C:
			return found
		case <-ctx.Done():
			return found
		}
	}
	return found
}
