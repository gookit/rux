package binding_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gookit/goutil/netutil/httpctype"
	"github.com/gookit/goutil/testutil"
	"github.com/gookit/goutil/x/assert"
	"github.com/gookit/rux/v2/pkg/binding"
)

var (
	userQuery = "age=12&name=inhere"
	userJSON  = `{"age": 12, "name": "inhere"}`
	userXML   = `<?xml version="1.0" encoding="UTF-8" ?>
<body>
    <age>12</age>
    <name>inhere</name>
</body>`
)

type User struct {
	Age  int    `query:"age" form:"age" xml:"age"`
	Name string `query:"name" form:"name" xml:"name"`
}

func TestAuto(t *testing.T) {
	is := assert.New(t)
	r := http.NewServeMux()

	r.HandleFunc("/AutoBind", func(w http.ResponseWriter, r *http.Request) {
		u := &User{}
		if ctype := r.Header.Get(httpctype.Key); ctype != "" {
			fmt.Printf(" - auto bind data by content type: %s\n", ctype)
		} else {
			fmt.Println(" - auto bind data from URL query string")
		}

		err := binding.Bind(r, u)
		testBoundedUserIsOK(is, err, u)
	})

	// post Form body
	w := testutil.MockRequest(r, http.MethodPost, "/AutoBind", &testutil.MD{
		Body: strings.NewReader(userQuery),
		Headers: testutil.M{
			httpctype.Key: httpctype.MIMEPOSTForm,
		},
	})
	is.Eq(http.StatusOK, w.Code)

	// post JSON body
	w = testutil.MockRequest(r, http.MethodPost, "/AutoBind", &testutil.MD{
		Body: strings.NewReader(userJSON),
		Headers: testutil.M{
			httpctype.Key: httpctype.MIMEJSON,
		},
	})
	is.Eq(http.StatusOK, w.Code)

	// post XML body
	w = testutil.MockRequest(r, http.MethodPost, "/AutoBind", &testutil.MD{
		Body: strings.NewReader(userXML),
		Headers: testutil.M{
			httpctype.Key: httpctype.MIMEXML,
		},
	})
	is.Eq(http.StatusOK, w.Code)

	// URL query string
	w = testutil.MockRequest(r, http.MethodGet, "/AutoBind?"+userQuery, nil)
	is.Eq(http.StatusOK, w.Code)
}

func TestHeaderBinder_Bind(t *testing.T) {
	req, err := http.NewRequest("POST", "/", nil)
	is := assert.New(t)
	is.NoErr(err)

	req.Header.Set("age", "12")
	req.Header.Set("name", "inhere")

	u := &User{}
	err = binding.Header.Bind(req, u)
	testBoundedUserIsOK(is, err, u)

	u = &User{}
	err = binding.Header.BindValues(req.Header, u)
	testBoundedUserIsOK(is, err, u)
}

func TestHeaderBinder_Bind_realRequest(t *testing.T) {
	type Trace struct {
		RequestID string `header:"X-Request-ID"`
	}
	type headers struct {
		Trace
		Token  string   `header:"x-token"`
		Limit  int      `header:"X-Limit"`
		Accept []string `header:"accept"`
		Skip   string   `header:"-"`
	}

	req, err := http.NewRequest("GET", "/", nil)
	assert.NoErr(t, err)
	req.Header.Set("User-Agent", "curl/8.5.0")
	req.Header.Set("Skip", "no")
	req.Header.Set("X-Request-ID", "r1")
	req.Header.Set("X-Token", "abc")
	req.Header.Set("X-Limit", "20")
	req.Header.Add("Accept", "text/html")
	req.Header.Add("Accept", "application/json")

	want := headers{
		Trace:  Trace{RequestID: "r1"},
		Token:  "abc",
		Limit:  20,
		Accept: []string{"text/html", "application/json"},
	}

	t.Run("Bind", func(t *testing.T) {
		var got headers
		assert.NoErr(t, binding.Header.Bind(req, &got))
		assert.Eq(t, want, got)
		assert.Eq(t, want.Accept, req.Header.Values("Accept"), "the request headers are not changed")
	})

	t.Run("BindValues", func(t *testing.T) {
		var got headers
		assert.NoErr(t, binding.Header.BindValues(req.Header, &got))
		assert.Eq(t, want, got)
	})

	t.Run("invalid value", func(t *testing.T) {
		bad := req.Clone(req.Context())
		bad.Header.Set("X-Limit", "many")
		assert.Err(t, binding.Header.Bind(bad, &headers{}))
	})

	t.Run("nested field", func(t *testing.T) {
		var got struct {
			Meta struct{ Id int } `header:"meta"`
		}
		assert.NoErr(t, binding.Header.BindValues(map[string][]string{"Meta.Id": {"3"}}, &got))
		assert.Eq(t, 3, got.Meta.Id)
	})

	t.Run("not a struct pointer", func(t *testing.T) {
		assert.Err(t, binding.Header.Bind(req, headers{}))
		assert.Err(t, binding.Header.Bind(req, nil))
	})
}

func testBoundedUserIsOK(is *assert.Assertions, err error, u *User) {
	is.NoErr(err)
	is.NotEmpty(u)
	is.Eq(12, u.Age)
	is.Eq("inhere", u.Name)
}
