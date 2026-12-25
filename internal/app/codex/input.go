package codex

import (
	"slices"
	"strings"
	"unicode"

	"github.com/openvandra/vandra/internal/app"
)

// looked are the images Codex can give the model as such, from their
// files; other files are named by path, for it to read.
var looked = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

func given(f app.File) bool { return looked[f.MediaType] }

// input is turn/start's input for p: the images before its text, its
// skill, then its text with the other images where they sit in it.
func input(p app.Prompt, skills []nativeSkill) []any {
	var skill any
	if strings.HasPrefix(p.Text, "/") {
		name, rest := p.Text[1:], ""
		if i := strings.IndexFunc(name, unicode.IsSpace); i >= 0 {
			name, rest = name[:i], strings.TrimLeftFunc(name[i:], unicode.IsSpace)
		}
		for _, s := range skills {
			if s.Enabled && s.Name == name {
				skill = map[string]any{"type": "skill", "name": s.Name, "path": s.Path}
				// What sat in the skill's name sits before the rest.
				cut := len(p.Text) - len(rest)
				p.Files = slices.Clone(p.Files)
				for i := range p.Files {
					p.Files[i].At = max(p.Files[i].At-cut, 0)
				}
				p.Text = rest
				break
			}
		}
	}
	var out []any
	for _, piece := range p.Pieces(given) {
		if skill != nil && piece.File == nil {
			out, skill = append(out, skill), nil
		}
		if piece.File != nil {
			out = append(out, map[string]any{"type": "localImage", "path": piece.File.Path})
			continue
		}
		out = append(out, map[string]any{"type": "text", "text": piece.Text, "text_elements": []any{}})
	}
	if skill != nil {
		out = append(out, skill)
	}
	if len(out) == 0 {
		out = append(out, map[string]any{"type": "text", "text": "", "text_elements": []any{}})
	}
	return out
}
