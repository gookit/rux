package binding

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
)

// HeaderTagName for binding data
var HeaderTagName = "header"

// HeaderBinder binding request header data to struct
//
// Header names are matched case-insensitively, and headers without a matching
// field are ignored.
type HeaderBinder struct {
	TagName string
}

// Name get name
func (HeaderBinder) Name() string {
	return "header"
}

// Bind Header data binding
func (b HeaderBinder) Bind(r *http.Request, ptr any) error {
	return decodeUrlValues(matchHeaders(r.Header, ptr, b.TagName), ptr, b.TagName, r)
}

// BindValues data from headers
func (b HeaderBinder) BindValues(headers map[string][]string, ptr any) error {
	return DecodeUrlValues(matchHeaders(headers, ptr, b.TagName), ptr, b.TagName)
}

// matchHeaders keeps the headers that name a field of the struct ptr points to,
// keyed by the name the decoder looks for. The decoder compares names exactly
// and rejects unknown ones, but every real request has headers such as
// User-Agent, and net/http stores "X-Request-ID" as "X-Request-Id".
//
// Targets other than a struct pointer are left to the decoder.
func matchHeaders(headers map[string][]string, ptr any, tagName string) map[string][]string {
	rt := reflect.TypeOf(ptr)
	if rt == nil || rt.Kind() != reflect.Ptr || rt.Elem().Kind() != reflect.Struct {
		return headers
	}

	names := make(map[string]string)
	for _, fd := range reflect.VisibleFields(rt.Elem()) {
		if fd.Anonymous || !fd.IsExported() {
			continue
		}

		name := tagNameOf(fd.Tag, tagName)
		if name == "-" {
			continue
		}
		if name == "" {
			name = fd.Name
		}
		if key := strings.ToLower(name); names[key] == "" {
			names[key] = name
		}
	}

	matched := make(map[string][]string, len(names))
	for key, values := range headers {
		// "Meta.Id" and "Ids[0]" address a value inside the field
		base, rest := key, ""
		if p := strings.IndexAny(key, ".["); p != -1 {
			base, rest = key[:p], key[p:]
		}

		if name, ok := names[strings.ToLower(base)]; ok {
			// the decoder writes to the slice while it fills a slice field
			matched[name+rest] = slices.Clone(values)
		}
	}
	return matched
}
