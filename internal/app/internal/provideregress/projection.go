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
	"unicode/utf8"

	"github.com/Bowl42/modelwire/dialect"
)

var ErrResponse = errors.New("invalid provider response")

const (
	maxRaw     = 1 << 20
	maxDecoded = 4 << 20
)

func readBody(response *http.Response, secret guard) ([]byte, error) {
	if secret.contains(response.Status) || secret.headers(response.Header) {
		return nil, ErrReflected
	}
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
	if secret.contains(string(body)) || secret.headers(response.Trailer) {
		return nil, ErrReflected
	}
	if err != nil || raw.N == 0 || len(body) > maxDecoded {
		return nil, ErrResponse
	}
	if err := scanJSON(body, secret); err != nil {
		return nil, err
	}
	return body, nil
}

func modelIDs(body []byte, name string) ([]string, error) {
	api, err := dialect.Lookup[*dialect.Models](name)
	if err != nil {
		return nil, ErrResponse
	}
	decoded := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
	list, err := api.ReadResponse(decoded, dialect.WithMaxBody(maxDecoded))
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
	return ids, nil
}

func scanJSON(body []byte, secret guard) error {
	return validateJSON(body, secret, false)
}

func validateJSON(body []byte, secret guard, schema bool) error {
	if !utf8.Valid(body) {
		return ErrResponse
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := scanValue(decoder, secret, 0, schema, false); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ErrResponse
	}
	return nil
}

func scanValue(decoder *json.Decoder, secret guard, depth int, schema, dynamic bool) error {
	token, err := decoder.Token()
	if err != nil || schema && token == nil {
		return ErrResponse
	}
	if text, ok := token.(string); ok && secret.contains(text) {
		return ErrReflected
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return nil
	}
	if depth >= 32 {
		return ErrResponse
	}
	keys := map[string]bool{}
	for decoder.More() {
		childMap := false
		if token == json.Delim('{') {
			field, err := decoder.Token()
			key, ok := field.(string)
			if secret.contains(key) {
				return ErrReflected
			}
			if err != nil || !ok || keys[key] || schema && !dynamic && key != strings.ToLower(key) {
				return ErrResponse
			}
			keys[key] = true
			childMap = depth == 0 && (key == "vars" || key == "json")
		}
		if err := scanValue(decoder, secret, depth+1, schema, childMap); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return ErrResponse
	}
	return nil
}
