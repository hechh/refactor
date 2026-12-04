package handler_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"platform-admin/internal/framework/handler"
)

func TestEndpointIDsAreUniqueAcrossGroupsAndMethods(t *testing.T) {
	engine, registrar := newRouter()
	first := group(t, registrar, "/first")
	second := group(t, registrar, "/second")
	if err := handler.GET(first, "/items", "items.list", noopHandler); err != nil {
		t.Fatal(err)
	}
	for _, register := range []func() error{
		func() error { return handler.GET(second, "/items", "items.list", noopHandler) },
		func() error { return handler.POST(first, "/items", "items.list", noopHandler) },
		func() error { return handler.POST(registrar, "/other", "items.list", noopHandler) },
	} {
		err := register()
		if err == nil || !strings.Contains(err.Error(), "items.list") || !strings.Contains(err.Error(), "GET /first/items") {
			t.Fatalf("duplicate ID error = %v", err)
		}
	}
	if len(engine.Routes()) != 1 || len(registrar.Endpoints()) != 1 {
		t.Fatal("rejected registration changed the route or endpoint directory")
	}
	if err := handler.POST(first, "/items", "items.create", noopHandler); err != nil {
		t.Fatalf("distinct ID for different method: %v", err)
	}
}

func TestEndpointRejectsInvalidIDs(t *testing.T) {
	engine, registrar := newRouter()
	for _, id := range []string{"", " ", "\t\n", " items.list", "items.list ", "\u3000"} {
		if err := handler.GET(registrar, "/items", id, noopHandler); err == nil {
			t.Errorf("accepted invalid ID %q", id)
		}
	}
	if len(engine.Routes()) != 0 || len(registrar.Endpoints()) != 0 {
		t.Fatal("invalid ID changed route or endpoint directory")
	}
}

func TestFailedRegistrationDoesNotReserveEndpointID(t *testing.T) {
	_, registrar := newRouter()
	if err := handler.GET(registrar, "/items", "items.list", noopHandler); err != nil {
		t.Fatal(err)
	}
	if err := handler.GET(registrar, "/items", "items.other", noopHandler); err == nil {
		t.Fatal("accepted conflicting route")
	}
	var nilHandler handler.Handler[request, response]
	if err := handler.POST(registrar, "/nil", "items.create", nilHandler); err == nil {
		t.Fatal("accepted nil handler")
	}
	if len(registrar.Endpoints()) != 1 {
		t.Fatal("failed registration added endpoint metadata")
	}
	if err := handler.GET(registrar, "/other", "items.other", noopHandler); err != nil {
		t.Fatalf("route conflict reserved ID: %v", err)
	}
	if err := handler.POST(registrar, "/items", "items.create", noopHandler); err != nil {
		t.Fatalf("nil handler reserved ID: %v", err)
	}
}

func TestEndpointDirectoryIsSharedAndReturnsCopies(t *testing.T) {
	_, registrar := newRouter()
	child := group(t, group(t, registrar, "/admin"), "/users")
	if err := handler.POST(child, "", "users.create", noopHandler); err != nil {
		t.Fatal(err)
	}
	if err := handler.GET(child, "/", "users.list", noopHandler); err != nil {
		t.Fatal(err)
	}
	want := []handler.Endpoint{
		{ID: "users.create", Method: http.MethodPost, Path: "/admin/users"},
		{ID: "users.list", Method: http.MethodGet, Path: "/admin/users/"},
	}
	if !reflect.DeepEqual(registrar.Endpoints(), want) || !reflect.DeepEqual(child.Endpoints(), want) {
		t.Fatalf("directory = %+v, want %+v", registrar.Endpoints(), want)
	}
	copy := child.Endpoints()
	copy[0].ID = "changed"
	copy[1].Path = "/changed"
	if !reflect.DeepEqual(registrar.Endpoints(), want) {
		t.Fatal("caller mutated registry through returned directory")
	}
}

func TestEndpointAvailableBeforeGlobalAndGroupAuthorization(t *testing.T) {
	engine, _ := newRouter()
	var registrar *handler.Registrar
	var observed []handler.Endpoint
	var groupIDs []string
	called := 0
	engine.Use(func(c *gin.Context) {
		endpoint, ok := registrar.Endpoint(c)
		if !ok {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		observed = append(observed, endpoint)
		if endpoint.ID != "users.read" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"denied": endpoint.ID})
			return
		}
		c.Next()
	})
	registrar = handler.NewRegistrar(engine)
	users := group(t, registrar, "/users", func(c *gin.Context) {
		endpoint, ok := registrar.Endpoint(c)
		if !ok {
			t.Error("group middleware cannot identify endpoint")
		}
		groupIDs = append(groupIDs, endpoint.ID)
		c.Next()
	})
	endpoint := func(c *gin.Context, _ *request, res *response) error {
		called++
		res.ResultName = c.Param("resource_id")
		return nil
	}
	if err := handler.GET(users, "/:resource_id", "users.read", endpoint); err != nil {
		t.Fatal(err)
	}
	if err := handler.POST(users, "/:resource_id", "users.edit", endpoint); err != nil {
		t.Fatal(err)
	}
	engine.GET("/unregistered", func(*gin.Context) { t.Error("unregistered handler ran") })
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/users/1?endpoint_id=users.edit", http.StatusOK},
		{http.MethodGet, "/users/2", http.StatusOK},
		{http.MethodPost, "/users/1", http.StatusForbidden},
		{http.MethodGet, "/missing", http.StatusForbidden},
		{http.MethodGet, "/unregistered", http.StatusForbidden},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-Endpoint-ID", "users.read")
		engine.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("%s %s returned %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if tc.method == http.MethodPost && w.Body.String() != `{"denied":"users.edit"}` {
			t.Fatalf("authorization response was replaced: %s", w.Body.String())
		}
		if tc.status == http.StatusOK && !strings.Contains(w.Body.String(), `"result_name":`) {
			t.Fatalf("missing endpoint response: %s", w.Body.String())
		}
	}
	if called != 2 || !reflect.DeepEqual(groupIDs, []string{"users.read", "users.read"}) {
		t.Fatalf("handler calls=%d, group IDs=%v", called, groupIDs)
	}
	want := []handler.Endpoint{
		{ID: "users.read", Method: http.MethodGet, Path: "/users/:resource_id"},
		{ID: "users.read", Method: http.MethodGet, Path: "/users/:resource_id"},
		{ID: "users.edit", Method: http.MethodPost, Path: "/users/:resource_id"},
	}
	if !reflect.DeepEqual(observed, want) {
		t.Fatalf("observed endpoints=%+v", observed)
	}
}

func TestEndpointConcurrentLookup(t *testing.T) {
	engine, registrar := newRouter()
	if err := handler.GET(registrar, "/items/:resource_id", "items.read", func(c *gin.Context, _ *request, res *response) error {
		endpoint, ok := registrar.Endpoint(c)
		if !ok || endpoint.ID != "items.read" {
			t.Error("lost endpoint identity")
		}
		res.ResultName = endpoint.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		t.Run("request", func(t *testing.T) {
			t.Parallel()
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items/1", nil))
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"result_name":"items.read"`) {
				t.Fatalf("response=%d %s", w.Code, w.Body.String())
			}
			if len(registrar.Endpoints()) != 1 {
				t.Fatal("endpoint directory changed")
			}
		})
	}
}
