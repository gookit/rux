package core

import (
	"net/http/httptest"
	"testing"

	"github.com/gookit/goutil/x/assert"
)

// The README documents optional suffixes after a param, e.g.
// "/blog/{title}[.html]" serving both "/blog/hello" and
// "/blog/hello.html" with title="hello" in both cases.
func TestRouter_OptionalSuffixAfterParam(t *testing.T) {
	r := New()
	r.GET("/blog/{title}[.html]", func(c *Context) {
		c.Text(200, "title:"+c.Param("title"))
	})

	for _, tc := range []struct{ path, want string }{
		{"/blog/hello", "title:hello"},
		{"/blog/hello.html", "title:hello"},
		{"/blog/my.post.html", "title:my.post"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		assert.Eq(t, 200, w.Code, "path=%s", tc.path)
		assert.Eq(t, tc.want, w.Body.String(), "path=%s", tc.path)
	}

}

// A required suffix after a param must be present for the route to match.
func TestRouter_ParamSuffixRequired(t *testing.T) {
	r := New()
	r.GET("/files/{name}.json", func(c *Context) {
		c.Text(200, "name:"+c.Param("name"))
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/files/report.json", nil))
	assert.Eq(t, 200, w.Code)
	assert.Eq(t, "name:report", w.Body.String())

	for _, p := range []string{"/files/report", "/files/report.xml", "/files/.json"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		assert.Eq(t, 404, w.Code, "path=%s", p)
	}
}
