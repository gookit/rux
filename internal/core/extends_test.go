package core

import (
	"net/url"
	"testing"

	"github.com/gookit/goutil/x/assert"
)

func TestBuildRequestURL_BasicSubstitution(t *testing.T) {
	u := NewBuildRequestURL().Path("/users/{id}").Build(M{"{id}": 42})
	assert.Eq(t, "/users/42", u.Path)
}

func TestBuildRequestURL_QueryString(t *testing.T) {
	u := NewBuildRequestURL().Path("/x").Build(M{"q": "hello"})
	assert.Eq(t, "/x", u.Path)
	assert.Eq(t, "hello", u.Query().Get("q"))
}

func TestBuildRequestURL_Reuse(t *testing.T) {
	langs := []string{"en", "untouched"}
	queries := url.Values{"lang": langs[:1]}
	params := M{"{id}": 1}
	b := NewBuildRequestURL().Path("/users/{id}").Queries(queries).Params(params)

	u := b.Build(M{"{id}": 2, "lang": "fr", "tab": "posts"})
	assert.Eq(t, "/users/2", u.Path)
	assert.Eq(t, url.Values{"lang": {"en", "fr"}, "tab": {"posts"}}, u.Query())

	u = b.Build()
	assert.Eq(t, "/users/1", u.Path)
	assert.Eq(t, url.Values{"lang": {"en"}}, u.Query())
	assert.Eq(t, "untouched", langs[1])
	assert.Eq(t, M{"{id}": 1}, params)
	assert.Eq(t, url.Values{"lang": {"en"}}, queries)
}

func TestBuildRequestURL_NilMaps(t *testing.T) {
	b := NewBuildRequestURL().Path("/users/{id}").Queries(nil).Params(nil)
	u := b.Build(M{"{id}": 9, "q": "ok"})
	assert.Eq(t, "/users/9", u.Path)
	assert.Eq(t, "ok", u.Query().Get("q"))
}
