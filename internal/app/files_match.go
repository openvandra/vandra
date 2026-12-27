package app

import (
	"container/heap"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/apppb"
)

type rankedFile struct {
	path      string
	highlight []uint32
	score     int
	length    int
}

// fileHeap keeps the worst retained match at its root.
type fileHeap []rankedFile

func (h fileHeap) Len() int           { return len(h) }
func (h fileHeap) Less(i, j int) bool { return betterFile(h[j], h[i]) }
func (h fileHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *fileHeap) Push(x any)        { *h = append(*h, x.(rankedFile)) }
func (h *fileHeap) Pop() any {
	x := (*h)[len(*h)-1]
	*h = (*h)[:len(*h)-1]
	return x
}

// betterFile orders by score, then shorter path, then path.
func betterFile(a, b rankedFile) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if a.length != b.length {
		return a.length < b.length
	}
	return a.path < b.path
}

// fileRank keeps the best limit paths for a text, scoring each as a
// case-insensitive subsequence match; its buffers are reused across paths.
type fileRank struct {
	// keep has the last word on a path about to be among the best.
	keep      func(path string) bool
	query     []rune
	ascii     [128]bool
	limit     int
	best      fileHeap
	path      []rune
	lower     []rune
	bonus     []int
	prev, row []int
	back      []int16
	first     []int
	last      []int
	end       int
}

func newFileRank(text string, limit int) *fileRank {
	query := []rune(text)
	for i, c := range query {
		query[i] = unicode.ToLower(c)
	}
	r := &fileRank{query: query, limit: limit, best: make(fileHeap, 0, limit),
		first: make([]int, len(query)), last: make([]int, len(query))}
	for _, c := range query {
		if c < 128 {
			r.ascii[c] = true
		}
	}
	return r
}

func (r *fileRank) add(path string) {
	f := rankedFile{path: path}
	if len(r.query) == 0 {
		f.score = -strings.Count(path, "/")
		f.length = utf8.RuneCountInString(path)
	} else {
		var ok bool
		f.score, ok = r.match(path)
		if !ok {
			return
		}
		f.length = len(r.path)
	}
	if len(r.best) == r.limit && !betterFile(f, r.best[0]) {
		return
	}
	if r.keep != nil && !r.keep(path) {
		return
	}
	if len(r.query) != 0 {
		if len(r.best) < r.limit {
			f.highlight = make([]uint32, len(r.query))
		} else {
			f.highlight = r.best[0].highlight
		}
		at, n := r.end, len(r.path)
		for j := len(r.query) - 1; j >= 0; j-- {
			f.highlight[j] = uint32(at)
			at = int(r.back[j*n+at])
		}
	}
	if len(r.best) < r.limit {
		heap.Push(&r.best, f)
	} else {
		r.best[0] = f
		heap.Fix(&r.best, 0)
	}
}

func (r *fileRank) files() []*apppb.FoundFile {
	slices.SortFunc(r.best, func(a, b rankedFile) int {
		if betterFile(a, b) {
			return -1
		}
		if betterFile(b, a) {
			return 1
		}
		return 0
	})
	out := make([]*apppb.FoundFile, len(r.best))
	for i, f := range r.best {
		out[i] = &apppb.FoundFile{Path: f.path, Highlight: f.highlight}
	}
	return out
}

// match reuses a row per query rune and records predecessors for highlights.
// The best gapped predecessor is carried forward, keeping the work O(path * query).
func (r *fileRank) match(path string) (int, bool) {
	r.path, r.lower = r.path[:0], r.lower[:0]
	base, matched := 0, 0
	for _, c := range path {
		r.path = append(r.path, c)
		lower := unicode.ToLower(c)
		r.lower = append(r.lower, lower)
		if c == '/' {
			base = len(r.path)
		}
		if matched < len(r.query) && lower == r.query[matched] {
			r.first[matched] = len(r.path) - 1
			matched++
		}
	}
	if matched != len(r.query) {
		return 0, false
	}
	n := len(r.path)
	for j, i := len(r.query)-1, n-1; j >= 0; i-- {
		if r.lower[i] == r.query[j] {
			r.last[j] = i
			j--
		}
	}
	r.bonus = slices.Grow(r.bonus[:0], n)[:n]
	r.prev = slices.Grow(r.prev[:0], n)[:n]
	r.row = slices.Grow(r.row[:0], n)[:n]
	r.back = slices.Grow(r.back[:0], n*len(r.query))[:n*len(r.query)]
	for i := range r.path {
		if c := r.lower[i]; c < 128 && !r.ascii[c] {
			continue
		}
		bonus := 16
		if i >= base {
			bonus += 14
		}
		if i == 0 || strings.ContainsRune("/_-. ", r.path[i-1]) {
			bonus += 24
		} else if unicode.IsLower(r.path[i-1]) && unicode.IsUpper(r.path[i]) {
			bonus += 20
		}
		r.bonus[i] = bonus
	}
	const missing = -1 << 28
	for j, c := range r.query {
		gap, from := missing, -1
		if j > 0 {
			for k := r.first[j-1]; k < r.first[j]-2 && k <= r.last[j-1]; k++ {
				if r.prev[k] != missing && r.prev[k]+2*k > gap {
					gap, from = r.prev[k]+2*k, k
				}
			}
		}
		// Only positions between the earliest prefix and latest suffix can match.
		for i := r.first[j]; i <= r.last[j]; i++ {
			if j > 0 && i-2 >= r.first[j-1] && i-2 <= r.last[j-1] && r.prev[i-2] != missing {
				if v := r.prev[i-2] + 2*(i-2); v > gap {
					gap, from = v, i-2
				}
			}
			score, parent := missing, -1
			if r.lower[i] == c {
				if j == 0 {
					score = r.bonus[i] - i
				} else {
					if from >= 0 {
						score, parent = gap-2*(i-1)+r.bonus[i], from
					}
					if i-1 >= r.first[j-1] && i-1 <= r.last[j-1] && r.prev[i-1] != missing {
						if v := r.prev[i-1] + 24 + r.bonus[i]; v > score {
							score, parent = v, i-1
						}
					}
				}
			}
			r.row[i] = score
			r.back[j*n+i] = int16(parent)
		}
		r.prev, r.row = r.row, r.prev
	}
	score := missing
	last := len(r.query) - 1
	for i := r.first[last]; i <= r.last[last]; i++ {
		v := r.prev[i]
		if v > score {
			score, r.end = v, i
		}
	}
	return score, score != missing
}
