package core

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/gookit/rux/v2/internal/util"
)

// Router is the central registration and dispatch object.
//
// A Router moves through two lifecycle stages:
//   - Registration: routes, groups, middlewares are added.
//   - Frozen: read-only. Routes are dispatched; further registration panics.
//
// The transition is one-way and happens via Freeze (real Freeze logic lands
// in Phase 4 — this file provides a stub).
type Router struct {
	Name string

	// Per-method static routes. Indexed by methodIndex().
	// nil for methods that have no static routes registered yet.
	staticRoutes [methodCount]map[string]*Route

	// Per-method dynamic radix trees. nil if no dynamic routes for that method.
	dynamicTrees [methodCount]*radixTree

	namedRoutes map[string]*Route
	routeList   []*Route

	// expandedRoutes holds the concrete-path Route clones produced by
	// optional-segment expansion. They are registered in the trees but are
	// not routeList entries, so Freeze must merge their chains too.
	expandedRoutes []*Route

	// Global middleware. Frozen into each route's finalChain on Freeze().
	globalChain HandlersChain

	currentGroupPrefix   string
	currentGroupHandlers HandlersChain

	// User-supplied fallback handlers (raw, no global middleware).
	noRoute   HandlersChain
	noAllowed HandlersChain

	// Composed fallback chains (globalChain + user handlers, or the internal
	// defaults). Built once in Freeze() so serving never writes to the Router.
	noRouteChain   HandlersChain
	noAllowedChain HandlersChain

	// Settings.
	OnError                HandlerFunc
	OnPanic                HandlerFunc
	interceptAll           string
	useEncodedPath         bool
	strictLastSlash        bool
	handleMethodNotAllowed bool
	handleFallbackRoute    bool

	frozen atomic.Bool
	// freezeOnce makes concurrent Freeze callers wait until the build is done;
	// frozen is only published afterwards.
	freezeOnce sync.Once
	counter    int

	ctxPool sync.Pool

	// Serving state, guarded by listenMu: the bound listener, its resolved
	// address and the last serve error (also exposed via Err()).
	listenMu   sync.Mutex
	ln         net.Listener
	listenAddr string
	err        error
}

// New constructs a Router with optional configuration.
func New(opts ...func(*Router)) *Router {
	r := &Router{
		Name:        "default",
		namedRoutes: make(map[string]*Route),
	}
	for _, opt := range opts {
		opt(r)
	}
	r.ctxPool.New = func() any {
		return &Context{index: -1, router: r}
	}
	return r
}

// Frozen reports whether the router is in frozen (read-only) state.
func (r *Router) Frozen() bool { return r.frozen.Load() }

/*************************************************************
 * Options
 *************************************************************/

// The WithXxx options take the value explicitly, so a setting can also be
// switched off (useful if a default ever changes) and several can be composed:
//
//	r := rux.New(rux.WithMethodNotAllowed(true), rux.WithEncodedPath(false))
func WithStrictLastSlash(on bool) func(*Router) {
	return func(r *Router) { r.strictLastSlash = on }
}

// WithEncodedPath matches against req.URL.EscapedPath() when on.
func WithEncodedPath(on bool) func(*Router) {
	return func(r *Router) { r.useEncodedPath = on }
}

// WithMethodNotAllowed enables 405 detection across methods when on.
func WithMethodNotAllowed(on bool) func(*Router) {
	return func(r *Router) { r.handleMethodNotAllowed = on }
}

// WithFallbackRoute enables the "/*" wildcard route as a global fallback when on.
func WithFallbackRoute(on bool) func(*Router) {
	return func(r *Router) { r.handleFallbackRoute = on }
}

// InterceptAll redirects all requests to the given path.
func InterceptAll(path string) func(*Router) {
	return func(r *Router) {
		r.interceptAll = strings.TrimSpace(path)
	}
}

// Enable-style aliases, kept so existing rux.New(rux.StrictLastSlash, ...) calls
// keep working. New code can use the WithXxx forms above.
func StrictLastSlash(r *Router)        { WithStrictLastSlash(true)(r) }
func UseEncodedPath(r *Router)         { WithEncodedPath(true)(r) }
func HandleMethodNotAllowed(r *Router) { WithMethodNotAllowed(true)(r) }
func HandleFallbackRoute(r *Router)    { WithFallbackRoute(true)(r) }

// Freeze marks the router read-only. Subsequent registration calls panic.
// It merges globalChain into each route's finalChain, builds the 404/405
// fallback chains (also globalChain-first) and mirrors GET routes onto HEAD.
// Idempotent — safe to call multiple times.
func (r *Router) Freeze() {
	if r.frozen.Load() {
		return
	}
	// Concurrent callers block in Do until the first one finished building;
	// frozen is published only after every chain is complete.
	r.freezeOnce.Do(r.buildFrozen)
}

// buildFrozen does the actual Freeze work, then marks the router frozen.
func (r *Router) buildFrozen() {
	mergeChain := func(route *Route) {
		if len(r.globalChain) == 0 {
			route.finalChain = route.chain
			return
		}
		merged := make(HandlersChain, 0, len(r.globalChain)+len(route.chain))
		merged = append(merged, r.globalChain...)
		merged = append(merged, route.chain...)
		route.finalChain = merged
	}

	for _, route := range r.routeList {
		mergeChain(route)
	}
	// Optional-segment clones are registered in the trees but live outside
	// routeList, so they need the same global-chain merge.
	for _, route := range r.expandedRoutes {
		mergeChain(route)
	}

	// Fallback responses run the global chain too: unmatched paths and method
	// mismatches must not be the one place that skips auth / security headers /
	// logging. Composed here (not per request) so the hot path stays read-only.
	r.noRouteChain = r.mergeGlobal(r.noRoute, internal404Handler)
	r.noAllowedChain = r.mergeGlobal(r.noAllowed, internal405Handler)

	r.mirrorGetToHead()
	r.frozen.Store(true)
}

// mergeGlobal returns globalChain followed by chain, substituting def when
// chain is empty. The result is never empty.
func (r *Router) mergeGlobal(chain HandlersChain, def HandlerFunc) HandlersChain {
	if len(chain) == 0 {
		chain = HandlersChain{def}
	}
	if len(r.globalChain) == 0 {
		return chain
	}
	merged := make(HandlersChain, 0, len(r.globalChain)+len(chain))
	merged = append(merged, r.globalChain...)
	merged = append(merged, chain...)
	return merged
}

// mirrorGetToHead copies every GET route to HEAD unless an explicit HEAD
// route already exists at that path. Required by P-9.
func (r *Router) mirrorGetToHead() {
	getIdx := methodIndex(GET)
	headIdx := methodIndex(HEAD)

	// Static.
	if getStatic := r.staticRoutes[getIdx]; getStatic != nil {
		if r.staticRoutes[headIdx] == nil {
			r.staticRoutes[headIdx] = make(map[string]*Route, len(getStatic))
		}
		head := r.staticRoutes[headIdx]
		for path, route := range getStatic {
			if _, exists := head[path]; !exists {
				head[path] = route
			}
		}
	}

	// Dynamic.
	if get := r.dynamicTrees[getIdx]; get != nil {
		if r.dynamicTrees[headIdx] == nil {
			r.dynamicTrees[headIdx] = newRadixTree()
		}
		head := r.dynamicTrees[headIdx]
		get.walk(func(path string, leaf *node) {
			if !head.hasExact(path) {
				head.insert(path, leaf.route)
			}
		})
	}
}

/*************************************************************
 * Route registration (Task 3.2)
 *************************************************************/

// Add registers a route on the given methods (defaults to GET if methods empty).
func (r *Router) Add(path string, handler HandlerFunc, methods ...string) *Route {
	route := newRoute(path, handler, methods)
	return r.AddRoute(route)
}

// AddNamed is like Add with a route name.
func (r *Router) AddNamed(name, path string, handler HandlerFunc, methods ...string) *Route {
	route := newNamedRoute(name, path, handler, methods)
	return r.AddRoute(route)
}

// AddRoute registers a pre-constructed Route.
func (r *Router) AddRoute(route *Route) *Route {
	r.appendRoute(route)
	return route
}

// Verb shortcuts.

func (r *Router) GET(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, GET).Use(mw...)
}
func (r *Router) HEAD(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, HEAD).Use(mw...)
}
func (r *Router) POST(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, POST).Use(mw...)
}
func (r *Router) PUT(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, PUT).Use(mw...)
}
func (r *Router) PATCH(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, PATCH).Use(mw...)
}
func (r *Router) DELETE(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, DELETE).Use(mw...)
}
func (r *Router) OPTIONS(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, OPTIONS).Use(mw...)
}
func (r *Router) CONNECT(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, CONNECT).Use(mw...)
}
func (r *Router) TRACE(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, TRACE).Use(mw...)
}

// anyMethods is the canonical order used by Any.
var anyMethods = []string{GET, POST, PUT, PATCH, DELETE, OPTIONS, HEAD, CONNECT, TRACE}

// Any registers a route on every supported HTTP method.
func (r *Router) Any(path string, h HandlerFunc, mw ...HandlerFunc) *Route {
	return r.Add(path, h, anyMethods...).Use(mw...)
}

// appendRoute formats the path, applies group context, expands optional
// segments, and dispatches to static or dynamic storage.
func (r *Router) appendRoute(route *Route) {
	if r.frozen.Load() {
		panic("rux: cannot add route after router is frozen")
	}

	// Apply group prefix and middlewares before dispatch. Routes registered
	// through a Group value carry their own context; closure-style groups (and
	// plain routes) use the router-level state.
	prefix, middles := r.currentGroupPrefix, r.currentGroupHandlers
	if route.groupPrefix != "" || route.groupChain != nil {
		prefix, middles = route.groupPrefix, route.groupChain
	}
	r.applyGroup(route, prefix, middles)

	if route.name != "" {
		r.namedRoutes[route.name] = route
	}
	r.routeList = append(r.routeList, route)

	// Preserve the registered (group-prefixed) path with {name} placeholders
	// so Route.ToURL can substitute them at URL-build time.
	route.originalPath = route.path

	// Expand optional segments into one or more concrete paths.
	if hasOptionalSegment(route.path) {
		util.ValidateOptionalSegments(route.path)
		r.counter++ // count as one user-defined route regardless of expansion
		for _, expandedPath := range parseOptionalSegments(route.path) {
			expandedRoute := *route
			expandedRoute.path = normalizePath(expandedPath)
			r.registerSingleRoute(&expandedRoute)
			r.expandedRoutes = append(r.expandedRoutes, &expandedRoute)
		}
		return
	}

	r.counter++
	// Convert {id} -> :id syntax so static-vs-dynamic detection is consistent
	// with the tree's expected format.
	route.path = normalizePath(convertParamSyntax(route.path))
	r.registerSingleRoute(route)
}

// registerSingleRoute stores route in the right per-method bucket.
func (r *Router) registerSingleRoute(route *Route) {
	if isStaticPath(route.path) {
		for _, m := range route.methods {
			idx := methodIndex(m)
			if idx < 0 {
				panic("rux: unknown method " + m)
			}
			if r.staticRoutes[idx] == nil {
				r.staticRoutes[idx] = make(map[string]*Route, 4)
			}
			if _, dup := r.staticRoutes[idx][route.path]; dup {
				panic("rux: duplicate static route: " + m + " " + route.path)
			}
			r.staticRoutes[idx][route.path] = route
		}
		return
	}

	for _, m := range route.methods {
		idx := methodIndex(m)
		if idx < 0 {
			panic("rux: unknown method " + m)
		}
		if r.dynamicTrees[idx] == nil {
			r.dynamicTrees[idx] = newRadixTree()
		}
		r.dynamicTrees[idx].insert(route.path, route)
	}
}

// applyGroup merges a group prefix and handlers into the route.
func (r *Router) applyGroup(route *Route, prefix string, middles HandlersChain) {
	routePath := r.formatPath(route.path)
	if prefix != "" {
		routePath = r.formatPath(prefix + routePath)
	}
	route.path = routePath

	if len(middles) > 0 {
		// Group middlewares run before route's own middlewares.
		merged := make(HandlersChain, 0, len(middles)+len(route.chain))
		merged = append(merged, middles...)
		merged = append(merged, route.chain...)
		route.chain = merged
	}
}

/*************************************************************
 * Task 3.3: Group / Use / NotFound / NotAllowed
 *************************************************************/

// Group registers all routes added inside fn under the given path prefix.
// Middlewares supplied as middles run before route-level middlewares.
// Nested Group calls compose: prefixes concatenate, handlers stack.
func (r *Router) Group(prefix string, fn func(), middles ...HandlerFunc) {
	prevPrefix := r.currentGroupPrefix
	r.currentGroupPrefix = prevPrefix + r.formatPath(prefix)

	prevHandlers := r.currentGroupHandlers
	if len(middles) > 0 {
		if len(prevHandlers) > 0 {
			// Create a fresh slice to avoid aliasing prevHandlers's backing array.
			r.currentGroupHandlers = append(append(HandlersChain{}, prevHandlers...), middles...)
		} else {
			r.currentGroupHandlers = middles
		}
	}

	fn()

	r.currentGroupPrefix = prevPrefix
	r.currentGroupHandlers = prevHandlers
}

// Use appends global middleware.
//
// It may be called any time before the router freezes (that is, before the first
// request); after that it panics. Declaring global middleware before your routes
// is still the clearest style, but the order is not enforced: global middleware
// is merged into every route chain when the router freezes, so a later Use call
// also covers routes that were registered earlier.
//
// Note: this means a Use call written inside a Group closure is global, not
// group-scoped. Pass middleware to Group (or use Group.Use on a Group value) when
// you want it to apply to that group only.
func (r *Router) Use(handlers ...HandlerFunc) {
	if r.frozen.Load() {
		panic("rux: cannot Use after router is frozen")
	}
	r.globalChain = append(r.globalChain, handlers...)
}

// NotFound sets the handlers chain for unmatched routes (404).
//
// The global middleware chain runs before these handlers, exactly like it does
// for matched routes, so auth / security headers / logging cannot be bypassed
// by requesting an unknown path.
//
// Must be called before the router is frozen (i.e. before the first request),
// same as Use/GET/...: the composed chain is built in Freeze().
func (r *Router) NotFound(handlers ...HandlerFunc) {
	if r.frozen.Load() {
		panic("rux: cannot NotFound after router is frozen")
	}
	r.noRoute = handlers
}

// NotAllowed sets the handlers chain for HTTP 405 responses.
// Only consulted when HandleMethodNotAllowed is enabled.
//
// Like NotFound, the global middleware chain runs first and this must be
// called before the router is frozen.
func (r *Router) NotAllowed(handlers ...HandlerFunc) {
	if r.frozen.Load() {
		panic("rux: cannot NotAllowed after router is frozen")
	}
	r.noAllowed = handlers
}

// Handlers returns the global middleware chain.
func (r *Router) Handlers() HandlersChain { return r.globalChain }

/*************************************************************
 * Task 3.5: Controller / Resource
 *************************************************************/

// ControllerFace is implemented by structs registered via Router.Controller.
// Each implementation places its route registrations inside AddRoutes; the
// Router applies the basePath as a group prefix.
type ControllerFace interface {
	AddRoutes(g *Router)
}

// RESTful action names, mapped to default HTTP methods.
const (
	IndexAction  = "Index"
	CreateAction = "Create"
	StoreAction  = "Store"
	ShowAction   = "Show"
	EditAction   = "Edit"
	UpdateAction = "Update"
	DeleteAction = "Delete"
)

// RESTFulActions maps action method names to their default HTTP verbs.
var RESTFulActions = map[string][]string{
	IndexAction:  {GET},
	CreateAction: {GET},
	StoreAction:  {POST},
	ShowAction:   {GET},
	EditAction:   {GET},
	UpdateAction: {PUT, PATCH},
	DeleteAction: {DELETE},
}

// Controller registers all routes from the controller's AddRoutes method
// under the given basePath, with shared middlewares.
func (r *Router) Controller(basePath string, c ControllerFace, middles ...HandlerFunc) {
	r.Group(basePath, func() {
		c.AddRoutes(r)
	}, middles...)
}

// Resource registers RESTful routes for the given controller struct.
//
//	Methods     Path                Action    Route Name
//	GET         /resource            Index    resource_index
//	GET         /resource/create     Create   resource_create
//	POST        /resource            Store    resource_store
//	GET         /resource/{id}       Show     resource_show
//	GET         /resource/{id}/edit  Edit     resource_edit
//	PUT/PATCH   /resource/{id}       Update   resource_update
//	DELETE      /resource/{id}       Delete   resource_delete
//
// If the controller has a Uses() map[string][]HandlerFunc method, per-action
// middlewares are wired automatically.
func (r *Router) Resource(basePath string, controller any, middles ...HandlerFunc) {
	cv := reflect.ValueOf(controller)
	if cv.Kind() != reflect.Ptr {
		panic("rux: Resource controller must be a pointer")
	}
	ct := cv.Type()
	if cv.Elem().Type().Kind() != reflect.Struct {
		panic("rux: Resource controller must be a pointer to struct")
	}

	var perActionMW = map[string][]HandlerFunc{}
	if m := cv.MethodByName("Uses"); m.IsValid() {
		if uses, ok := m.Interface().(func() map[string][]HandlerFunc); ok {
			perActionMW = uses()
		}
	}

	resName := strings.ToLower(ct.Elem().Name())
	basePath = strings.TrimRight(basePath, "/") + "/" + resName

	r.Group(basePath, func() {
		for action, methods := range RESTFulActions {
			m := cv.MethodByName(action)
			if !m.IsValid() {
				continue
			}
			handler, ok := m.Interface().(func(*Context))
			if !ok {
				continue
			}
			routeName := resName + "_" + strings.ToLower(action)

			var route *Route
			switch action {
			case IndexAction, StoreAction:
				route = r.AddNamed(routeName, "/", handler, methods...)
			case CreateAction:
				route = r.AddNamed(routeName, "/"+strings.ToLower(action)+"/", handler, methods...)
			case EditAction:
				route = r.AddNamed(routeName, "{id}/"+strings.ToLower(action)+"/", handler, methods...)
			default: // Show, Update, Delete
				route = r.AddNamed(routeName, "{id}/", handler, methods...)
			}

			if mws, ok := perActionMW[action]; ok {
				route.Use(mws...)
			}
		}
	}, middles...)
}

/*************************************************************
 * Static file helpers (Task 3.6)
 *************************************************************/

// StaticFile registers a single static file under the given path.
func (r *Router) StaticFile(path, filePath string) *Route {
	return r.GET(path, func(c *Context) { c.File(filePath) })
}

// StaticDir serves files from rootDir under prefixURL using http.FileServer.
// Inside a closure-style Group the group prefix is included when stripping.
func (r *Router) StaticDir(prefixURL, rootDir string) *Route {
	return r.addStatic(prefixURL, http.FileServer(http.Dir(rootDir)))
}

// StaticFS serves files from the given http.FileSystem under prefixURL.
func (r *Router) StaticFS(prefixURL string, fs http.FileSystem) *Route {
	return r.addStatic(prefixURL, http.FileServer(fs))
}

// addStatic registers a file-server wildcard route. The handler strips the full
// (group-prefixed) URL so the request path matches what the router routed.
func (r *Router) addStatic(prefixURL string, fileHandler http.Handler) *Route {
	fh := http.StripPrefix(r.fullPath(prefixURL), fileHandler)
	return r.GET(prefixURL+"/*file", func(c *Context) {
		fh.ServeHTTP(c.Resp, c.Req)
	})
}

// fullPath resolves a group-relative path against the current group prefix.
func (r *Router) fullPath(path string) string {
	return r.formatPath(r.currentGroupPrefix + r.formatPath(path))
}

// StaticFiles serves files from rootDir under prefixURL. The exts argument
// is reserved for future extension filtering and is currently ignored.
func (r *Router) StaticFiles(prefixURL, rootDir, exts string) *Route {
	fs := http.FileServer(http.Dir(rootDir))
	_ = exts // reserved for future extension filtering
	return r.GET(fmt.Sprintf("%s/*file", prefixURL), func(c *Context) {
		c.Req.URL.Path = c.Param("file")
		fs.ServeHTTP(c.Resp, c.Req)
	})
}

/*************************************************************
 * Inspection (Task 3.7 subset — used here by Resource tests)
 *************************************************************/

// GetRoute returns a named route or nil.
func (r *Router) GetRoute(name string) *Route { return r.namedRoutes[name] }

// NamedRoutes returns the map of named routes.
func (r *Router) NamedRoutes() map[string]*Route { return r.namedRoutes }

// Routes returns all routes as RouteInfo snapshots in registration order.
func (r *Router) Routes() []RouteInfo {
	out := make([]RouteInfo, 0, len(r.routeList))
	for _, route := range r.routeList {
		out = append(out, route.Info())
	}
	return out
}

// IterateRoutes calls fn for each registered route in registration order.
func (r *Router) IterateRoutes(fn func(*Route)) {
	for _, route := range r.routeList {
		fn(route)
	}
}

// Err returns the most recent error from Bind / Listen* / ServeListener, or nil
// when the last serve ended without one.
func (r *Router) Err() error {
	r.listenMu.Lock()
	defer r.listenMu.Unlock()
	return r.err
}

// String returns a human-readable snapshot of registered routes.
func (r *Router) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Routes Count: %d\n", r.counter)
	for _, route := range r.routeList {
		fmt.Fprintf(&b, "  %s\n", route)
	}
	return b.String()
}

// BuildURL builds a request URL for the named route. buildArgs are forwarded
// to Route.ToURL; see that method for accepted shapes.
func (r *Router) BuildURL(name string, buildArgs ...any) *url.URL {
	route := r.GetRoute(name)
	if route == nil {
		panic("rux: BuildURL: unknown route " + name)
	}
	return route.ToURL(buildArgs...)
}

// BuildRequestURL is an alias of BuildURL retained for v1 compatibility.
func (r *Router) BuildRequestURL(name string, buildArgs ...any) *url.URL {
	return r.BuildURL(name, buildArgs...)
}

// Match looks up route + params for an offline test or debugging.
// The hot ServeHTTP path does NOT call this — it uses an internal
// signature that writes params directly into Context with zero allocation.
func (r *Router) Match(method, path string) (*Route, []Param, bool) {
	if !r.frozen.Load() {
		r.Freeze()
	}
	idx := methodIndex(strings.ToUpper(method))
	if idx < 0 {
		return nil, nil, false
	}
	path = r.formatPath(path)

	if m := r.staticRoutes[idx]; m != nil {
		if route, ok := m[path]; ok {
			return route, nil, true
		}
	}
	if tree := r.dynamicTrees[idx]; tree != nil {
		var ps Params
		if route, ok := tree.lookup(path, &ps); ok {
			return route, ps.Snapshot(), true
		}
	}
	return nil, nil, false
}

// formatPath applies the router's path policy.
func (r *Router) formatPath(path string) string {
	if path == "" || path == "/" {
		return "/"
	}
	path = strings.TrimSpace(path)
	if !r.strictLastSlash && len(path) > 1 && path[len(path)-1] == '/' {
		path = strings.TrimRight(path, "/")
	}
	if path == "" || path == "/" {
		return "/"
	}
	if path[0] != '/' {
		return "/" + path
	}
	if len(path) > 1 && path[1] == '/' {
		return "/" + strings.TrimLeft(path, "/")
	}
	return path
}
