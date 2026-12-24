package app

// TranscriptIndex keeps where the items of transcripts are in the agents'
// files, so that a transcript need not be read whole again after the Node
// restarts. It is a cache: all it holds can be read again from the agents'
// files. A transcript is named by a key standing for its files.
//
// What it keeps holds only under TranscriptFormat: an index kept under
// another is indexed again.
type TranscriptIndex interface {
	// Head returns how far transcript key is indexed; ok is false if it
	// is not.
	Head(key string) (h TranscriptHead, ok bool, err error)
	// Mark returns the last mark of transcript key at or before item; ok
	// is false if there is none.
	Mark(key string, item int) (m TranscriptMark, ok bool, err error)
	// Usage returns what the requests of transcript key's usage items in
	// [from, to) used, by item. Of each, what prices it is kept: Provider,
	// Through, Model, At, Tokens, Unpriced and Window.
	Usage(key string, from, to int) (map[int]Usage, error)
	// Save drops what was kept of transcript key's items from on, then
	// keeps marks and usage, of items below h.Items, and h, all at once.
	Save(key string, from int, h TranscriptHead, marks []TranscriptMark, usage map[int]Usage) error
}

// TranscriptFormat versions what an index keeps, and the projection it
// counts items by: marks, usage, titles, the meter's and the tasks' state, where
// its offsets count from, and the items the shipped agents project from
// their lines. A change to any of them makes it another format;
// TestTranscriptFormat fails until this and the digest the test records
// are both changed.
const TranscriptFormat = 7

// TranscriptHead is how far a transcript is indexed: its first Items items,
// read from Segments, one per file.
type TranscriptHead struct {
	Epoch []byte
	// Reindex keeps only the offset origin after verifying Segments.
	// The usage must be metered again from the original files.
	Reindex bool
	// Begun marks an epoch derived from the first line; Chained, one
	// derived from the epoch before a rewrite.
	Begun, Chained bool
	Items          int
	// Meter is the State of the meter that read the lines indexed.
	Meter []byte
	// Title is the latest title the agent recorded, published or not.
	Title string
	// Tasks is what the index learned of the background tasks so far.
	Tasks    []byte
	Segments []TranscriptSegment
	// Tailed marks a transcript first shown from its tail, its offsets
	// counting from Cut, the byte of its agent's file the tail starts at;
	// Start is the offset of its first item once indexed up to Cut.
	Tailed bool
	Cut    int64
	Start  uint64
	// Prev is the epoch it stood under before its tail was found again,
	// past what it had indexed, and PrevStart the offset of its first item
	// then.
	Prev      []byte
	PrevStart uint64
}

// TranscriptSegment is how far one file of a transcript is indexed: its
// first Size bytes, whose Probe tells them from other bytes. Full marks a
// copied part read whole.
type TranscriptSegment struct {
	Size  int64
	Full  bool
	Probe []byte
}

// TranscriptMark is where item Item is: the K-th item projected from the
// line starting at byte Line of segment Seg. The zero mark, at the start,
// stands before any item.
type TranscriptMark struct {
	Item int
	Seg  int
	Line int64
	K    int
}
