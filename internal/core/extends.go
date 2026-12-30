package core

import (
	"io"
	"maps"
	"net/url"
	"regexp"
	"strings"

	"github.com/gookit/goutil"
)

// M is a generic map type used for params, payloads, and URL builders.
type M map[string]any

// varRegex matches path variables like {id} or {uid:\d+}
var varRegex = regexp.MustCompile(`{[^/]+}`)

/*************************************************************
 * Extends interfaces definition
 *************************************************************/

// Renderer interface for template rendering.
type Renderer interface {
	Render(io.Writer, string, any, *Context) error
}

// Validator interface for struct validation.
type Validator interface {
	Validate(i any) error
}

/*************************************************************
 * Quick build uri by route name
 *************************************************************/

// BuildRequestURL builds a *url.URL from a path template with placeholders.
type BuildRequestURL struct {
	queries url.Values
	params  M
	path    string
	scheme  string
	host    string
	user    *url.Userinfo
}

// NewBuildRequestURL returns an empty builder.
func NewBuildRequestURL() *BuildRequestURL {
	return &BuildRequestURL{
		queries: make(url.Values),
		params:  make(M),
	}
}

// Queries set Queries
func (b *BuildRequestURL) Queries(queries url.Values) *BuildRequestURL {
	b.queries = queries
	return b
}

// Params set Params
func (b *BuildRequestURL) Params(params M) *BuildRequestURL {
	b.params = params
	return b
}

// Scheme set Scheme
func (b *BuildRequestURL) Scheme(scheme string) *BuildRequestURL {
	b.scheme = scheme
	return b
}

// User set User
func (b *BuildRequestURL) User(username, password string) *BuildRequestURL {
	b.user = url.UserPassword(username, password)
	return b
}

// Host set Host
func (b *BuildRequestURL) Host(host string) *BuildRequestURL {
	b.host = host
	return b
}

// Path set Path
func (b *BuildRequestURL) Path(path string) *BuildRequestURL {
	b.path = path
	return b
}

// Build url. Keys in withParams that look like "{name}" populate path params;
// any other key becomes a query string parameter. These values apply only
// to this call and leave the configured parameters untouched.
func (b *BuildRequestURL) Build(withParams ...M) *url.URL {
	path := b.path
	queries, params := b.queries, b.params

	if len(withParams) > 0 && len(withParams[0]) > 0 {
		queries = make(url.Values, len(b.queries))
		for key, values := range b.queries {
			// Add may otherwise append into the caller's backing array.
			queries[key] = values[:len(values):len(values)]
		}
		params = make(M, len(b.params))
		maps.Copy(params, b.params)

		for k, d := range withParams[0] {
			if strings.IndexByte(k, '{') == -1 && strings.IndexByte(k, '}') == -1 {
				queries.Add(k, goutil.String(d))
			} else {
				params[k] = goutil.String(d)
			}
		}
	}

	var u = new(url.URL)

	u.Scheme = b.scheme
	u.User = b.user
	u.Host = b.host
	u.Path = path
	u.RawQuery = queries.Encode()

	ss := varRegex.FindAllString(path, -1)

	if len(ss) == 0 {
		return u
	}

	var n string
	var varParams = make(map[string]string)

	for _, str := range ss {
		nvStr := str[1 : len(str)-1]

		if strings.IndexByte(nvStr, ':') > 0 {
			nv := strings.SplitN(nvStr, ":", 2)
			n, _ = strings.TrimSpace(nv[0]), strings.TrimSpace(nv[1])
			varParams[str] = "{" + n + "}"
		} else {
			varParams[str] = str
		}
	}

	for paramRegex, name := range varParams {
		path = strings.NewReplacer(paramRegex, goutil.String(params[name])).Replace(path)
	}

	u.Path = path

	return u
}
