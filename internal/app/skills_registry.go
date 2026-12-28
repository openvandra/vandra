package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	defaultSkillRegistryURL  = "https://skills.sh"
	skillRegistryTimeout     = 10 * time.Second
	skillRegistryMaxBody     = 1 << 20
	skillRegistryMaxQuery    = 128
	skillRegistryDefaultLim  = 20
	skillRegistryMaxLim      = 50
	skillSearchRegistryQuery = "skill.searchRegistry"
)

type skillsShItem struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	SkillID    string `json:"skillId"`
	Name       string `json:"name"`
	Installs   int64  `json:"installs"`
	IsOfficial bool   `json:"isOfficial"`
}

type skillsShResponse struct {
	Skills []skillsShItem `json:"skills"`
	Error  string         `json:"error"`
}

func (a *App) registryBaseURL() string {
	if a.skillRegistryURL != "" {
		return strings.TrimRight(a.skillRegistryURL, "/")
	}
	return defaultSkillRegistryURL
}

type skillRegistrySearcher struct{ a *App }

func (q skillRegistrySearcher) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.SearchSkillRegistry{}
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed query")
	}
	query := strings.TrimSpace(m.GetQuery())
	if len(query) > skillRegistryMaxQuery || !printableLine(query) {
		return nil, invalid("invalid search query")
	}
	limit := int(m.GetLimit())
	if limit <= 0 {
		limit = skillRegistryDefaultLim
	}
	if limit > skillRegistryMaxLim {
		limit = skillRegistryMaxLim
	}

	base := q.a.registryBaseURL()
	shortFilter := ""
	var endpoint string
	if utf8.RuneCountInString(query) < 2 {
		// skills.sh /api/search rejects queries shorter than 2 characters; fall back
		// to the popular directory and filter locally for 1-character queries.
		endpoint = base + "/api/skills/all-time/0"
		shortFilter = strings.ToLower(query)
	} else {
		endpoint = fmt.Sprintf("%s/api/search?q=%s&limit=%d", base, url.QueryEscape(query), limit)
	}

	cctx, cancel := context.WithTimeout(ctx, skillRegistryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "failed to build registry request"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Vandra-SkillHub")

	client := &http.Client{
		Timeout: skillRegistryTimeout,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return http.ErrUseLastResponse
			}
			if strings.HasPrefix(base, "https://") && next.URL.Scheme != "https" {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "skills.sh unreachable: " + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, skillRegistryMaxBody))
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "reading skills.sh response failed"}
	}
	var parsed skillsShResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: fmt.Sprintf("skills.sh returned invalid JSON (HTTP %d)", resp.StatusCode)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(parsed.Error)
		if msg == "" {
			msg = fmt.Sprintf("skills.sh returned HTTP %d", resp.StatusCode)
		}
		return nil, &state.Rejection{Code: "unavailable", Message: msg}
	}

	out := &apppb.SearchedSkillRegistry{}
	for _, item := range parsed.Skills {
		if len(out.Skills) >= limit {
			break
		}
		source := strings.TrimSpace(item.Source)
		skillID := strings.TrimSpace(item.SkillID)
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = skillID
		}
		if skillID == "" {
			skillID = name
		}
		if name == "" || source == "" {
			continue
		}
		if shortFilter != "" &&
			!strings.Contains(strings.ToLower(name), shortFilter) &&
			!strings.Contains(strings.ToLower(skillID), shortFilter) &&
			!strings.Contains(strings.ToLower(source), shortFilter) {
			continue
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = source + "/" + skillID
		}
		installable := githubSlugRe.MatchString(source)
		pageURL := defaultSkillRegistryURL + "/" + strings.TrimLeft(id, "/")
		out.Skills = append(out.Skills, &apppb.RegistrySkill{
			Id:          id,
			Name:        name,
			SkillId:     skillID,
			Source:      source,
			Installs:    item.Installs,
			Official:    item.IsOfficial,
			Installable: installable,
			Url:         pageURL,
		})
	}
	return proto.Marshal(out)
}
