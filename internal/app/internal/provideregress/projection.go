package provideregress

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/openai/models"
)

var ErrResponse = errors.New("invalid provider response")

const (
	maxRaw     = 1 << 20
	maxDecoded = 4 << 20
)

func projectModels(response *http.Response) ([]string, error) {
	if len(response.Header.Values("Content-Encoding")) > 1 || response.ContentLength > maxRaw {
		return nil, ErrResponse
	}
	raw := &io.LimitedReader{R: response.Body, N: maxRaw + 1}
	var reader io.Reader = raw
	switch strings.ToLower(response.Header.Get("Content-Encoding")) {
	case "", "identity":
	case "gzip":
		compressed, err := gzip.NewReader(raw)
		if err != nil {
			return nil, ErrResponse
		}
		defer func() { _ = compressed.Close() }()
		reader = compressed
	default:
		return nil, ErrResponse
	}
	body, err := io.ReadAll(io.LimitReader(reader, maxDecoded+1))
	if err != nil || raw.N == 0 || len(body) > maxDecoded || !boundedJSON(body) {
		return nil, ErrResponse
	}
	decoded := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
	list, err := models.Models.ReadResponse(decoded, dialect.WithMaxBody(maxDecoded))
	if err != nil || len(list.Models) > 256 {
		return nil, ErrResponse
	}
	ids := make([]string, 0, len(list.Models))
	for _, model := range list.Models {
		if len(model.ID) == 0 || len(model.ID) > 128 || strings.IndexFunc(model.ID, unicode.IsControl) >= 0 {
			return nil, ErrResponse
		}
		ids = append(ids, model.ID)
	}
	encoded, err := json.Marshal(ids)
	if err != nil || len(encoded) > 64<<10 {
		return nil, ErrResponse
	}
	return ids, nil
}

func boundedJSON(body []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return err == io.EOF && depth == 0 && json.Valid(body)
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > 32 {
				return false
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}
