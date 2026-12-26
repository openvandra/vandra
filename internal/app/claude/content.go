package claude

import (
	"encoding/base64"
	"fmt"
	"os"

	"github.com/openvandra/vandra/internal/app"
)

// maxImage bounds an image sent to the model as one: the API takes up to
// 5 MB of base64. Larger ones, and other files, are named by path, for
// Claude Code to read with its tools.
const maxImage = 5_000_000 / 4 * 3

// looked are the images the model can be given as such.
var looked = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

func given(f app.File) bool { return looked[f.MediaType] && f.Size <= maxImage }

// content is a user message's content for p: its text alone, or blocks of
// its text with its images where they sit in it; those placed before the
// text come first, as the API advises.
func content(p app.Prompt) (any, error) {
	pieces := p.Pieces(given)
	var blocks []any
	images := 0
	for _, piece := range pieces {
		if piece.File == nil {
			blocks = append(blocks, map[string]any{"type": "text", "text": piece.Text})
			continue
		}
		f := piece.File
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, fmt.Errorf("claude: reading %s: %w", f.Name, err)
		}
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": f.MediaType, "data": base64.StdEncoding.EncodeToString(data),
		}})
		images++
	}
	if images == 0 {
		return p.Told(given), nil
	}
	return blocks, nil
}
