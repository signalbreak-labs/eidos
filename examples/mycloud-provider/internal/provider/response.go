package provider

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// decodeResponse returns the JSON object in the body of a response or, if
// envelope is set, the object in that property of it. It is an error if there
// is no object, since nothing would be read from the response then.
func decodeResponse(resp *http.Response, envelope string) (map[string]any, error) {
	var data map[string]any
	if err := decodeNonEmpty(resp.Body, &data); err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errors.New("the response is null instead of an object")
	}
	if envelope == "" {
		return data, nil
	}
	switch enveloped := data[envelope].(type) {
	case map[string]any:
		return enveloped, nil
	case []any:
		// Some APIs return one object as a list with one element.
		if len(enveloped) > 0 {
			if first, ok := enveloped[0].(map[string]any); ok {
				return first, nil
			}
		}
	}
	// A response that is not in its envelope is the object itself.
	return data, nil
}

// decodeWholeResponse returns an object that has the whole response as the
// value of property, for a response that is not an object itself. If envelope
// is set, the response is that property of the body. With text, a body that is
// not JSON is the value as it is.
func decodeWholeResponse(resp *http.Response, envelope, property string, text bool) (map[string]any, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if text && len(body) > 0 && !isJSON(resp.Header.Get("Content-Type")) {
		// The body can still be a JSON string.
		var value string
		if json.Unmarshal(body, &value) != nil {
			value = string(body)
		}
		return map[string]any{property: value}, nil
	}
	var value any
	if err := decodeNonEmpty(strings.NewReader(string(body)), &value); err != nil {
		return nil, err
	}
	if object, ok := value.(map[string]any); ok && envelope != "" {
		if enveloped, ok := object[envelope]; ok {
			value = enveloped
		}
	}
	if value == nil {
		return nil, errors.New("the response is null")
	}
	return map[string]any{property: value}, nil
}

// decodeNonEmpty decodes JSON. Other than decodeBody, it reports an empty body.
func decodeNonEmpty(body io.Reader, value any) error {
	decoder := json.NewDecoder(body)
	decoder.UseNumber()
	err := decoder.Decode(value)
	if errors.Is(err, io.EOF) {
		return errors.New("the response is empty")
	}
	return err
}

// isJSON reports whether a Content-Type is JSON, such as application/json or
// application/problem+json.
func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"))
}
