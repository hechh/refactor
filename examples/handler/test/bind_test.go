package handler_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"platform-admin/internal/framework/handler"
)

type unreadableBody struct{}

func (unreadableBody) Read([]byte) (int, error) { panic("GET read the request body") }
func (unreadableBody) Close() error             { return nil }

func TestGETBindsPathAndScalarsWithoutReadingBody(t *testing.T) {
	engine, registrar := newRouter()
	g := group(t, registrar, "/resources/:resource_id")
	called := false
	if err := handler.GET(g, "/details", "GET:/details", func(_ *gin.Context, req *request, _ *response) error {
		called = true
		if req.ResourceID != 9223372036854775807 || req.UserName != "A B" ||
			!req.Enabled || req.Weight != 1.25 || req.Count != 4294967295 {
			t.Errorf("unexpected GET input: %v", req)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/resources/9223372036854775807/details?user_name=A+B&enabled=true&weight=1.25&count=4294967295", unreadableBody{})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if !called || w.Code >= 400 {
		t.Fatalf("GET did not reach handler: called=%v, status=%d", called, w.Code)
	}
}

func TestGETRejectsInvalidInputBeforeCallingHandler(t *testing.T) {
	engine, registrar := newRouter()
	if err := handler.GET(registrar, "/resources/:resource_id", "GET:/resources/:resource_id", func(*gin.Context, *request, *response) error {
		t.Error("called handler for invalid GET input")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{
		"bad", "9223372036854775808", "1?count=-1", "1?count=4294967296", "1?enabled=maybe", "1?weight=bad"} {
		t.Run(suffix, func(t *testing.T) {
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/resources/"+suffix, nil))
			if w.Code != http.StatusBadRequest || w.Body.Len() != 0 {
				t.Fatalf("invalid input returned %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestPOSTBindsJSONAndPathButNotQuery(t *testing.T) {
	engine, registrar := newRouter()
	called := false
	if err := handler.POST(registrar, "/resources/:resource_id", "POST:/resources/:resource_id", func(_ *gin.Context, req *request, _ *response) error {
		called = true
		tags := req.Tags
		if req.ResourceID != 42 || req.UserName != "Ada" || !req.Enabled ||
			req.Count != 0 || len(tags) != 1 || tags[0] != "one" {
			t.Errorf("unexpected POST input: %v", req)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/resources/42?count=123&resource_id=99&bad=%ZZ", strings.NewReader(`{"user_name":"Ada","enabled":true,"tags":["one"]}`))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if !called || w.Code >= 400 {
		t.Fatalf("POST did not reach handler: called=%v, status=%d", called, w.Code)
	}
}

func TestPOSTRejectsMultipleContentTypes(t *testing.T) {
	engine, registrar := newRouter()
	if err := handler.POST(registrar, "/action", "POST:/action", func(*gin.Context, *request, *response) error {
		t.Error("called handler for conflicting Content-Type headers")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(`{}`))
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Content-Type", "application/protobuf")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType || w.Body.Len() != 0 {
		t.Fatalf("multiple media types returned %d %s", w.Code, w.Body.String())
	}
}

func TestPOSTRejectsInvalidInputBeforeCallingHandler(t *testing.T) {
	engine, registrar := newRouter()
	if err := handler.POST(registrar, "/resources/:resource_id", "POST:/resources/:resource_id", func(*gin.Context, *request, *response) error {
		t.Error("called handler for invalid POST input")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, media, body string
		status                  int
	}{
		{"empty", "1", "application/json", ``, 400},
		{"array", "1", "application/json", `[]`, 400},
		{"null", "1", "application/json", `null`, 400},
		{"malformed", "1", "application/json", `{"user_name":`, 400},
		{"trailing", "1", "application/json", `{} {}`, 400},
		{"unknown", "1", "application/json", `{"extra":true}`, 400},
		{"bad value", "1", "application/json", `{"enabled":"not bool"}`, 400},
		{"unmapped alias", "1", "application/json", `{"userName":"Bob"}`, 400},
		{"path name", "1", "application/json", `{"resource_id":1}`, 400},
		{"path alias default", "1", "application/json", `{"resourceId":0}`, 400},
		{"path alias null", "1", "application/json", `{"resourceId":null}`, 400},
		{"bad path", "bad", "application/json", `{}`, 400},
		{"missing media", "1", "", `{}`, 415},
		{"non-json media", "1", "application/protobuf", `{}`, 415},
		{"invalid media", "1", "application/json; charset", `{}`, 415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/resources/"+tc.path+"?enabled=true", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.media)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != tc.status || w.Body.Len() != 0 {
				t.Fatalf("invalid input returned %d %s, want %d with no body", w.Code, w.Body.String(), tc.status)
			}
		})
	}
}

func TestPOSTValidatesBindingTagsWithAndWithoutPath(t *testing.T) {
	type input struct {
		Name string `json:"name" binding:"required"`
		Page int    `json:"page" binding:"required,min=1"`
	}
	for _, route := range []string{"/action", "/action/:id"} {
		t.Run(route, func(t *testing.T) {
			engine, registrar := newRouter()
			called := false
			if err := handler.POST(registrar, route, "action", func(_ *gin.Context, req *input, res *response) error {
				called = true
				if req.Name != "Ada" || req.Page != 1 {
					t.Errorf("unexpected input: %+v", req)
				}
				res.ResultName = req.Name
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name, body string
				status     int
			}{
				{"missing name", `{"page":1}`, http.StatusBadRequest},
				{"missing page", `{"name":"Ada"}`, http.StatusBadRequest},
				{"zero page", `{"name":"Ada","page":0}`, http.StatusBadRequest},
				{"negative page", `{"name":"Ada","page":-1}`, http.StatusBadRequest},
				{"valid", `{"name":"Ada","page":1}`, http.StatusOK},
			} {
				t.Run(tc.name, func(t *testing.T) {
					called = false
					w := httptest.NewRecorder()
					req := httptest.NewRequest(http.MethodPost, strings.ReplaceAll(route, ":id", "42"), strings.NewReader(tc.body))
					req.Header.Set("Content-Type", "application/json")
					engine.ServeHTTP(w, req)
					if w.Code != tc.status || called != (tc.status == http.StatusOK) {
						t.Fatalf("status=%d, called=%v, want status=%d", w.Code, called, tc.status)
					}
					if tc.status == http.StatusBadRequest && w.Body.Len() != 0 {
						t.Fatalf("invalid input returned a body: %s", w.Body.String())
					}
					if tc.status == http.StatusOK && !strings.Contains(w.Body.String(), `"result_name":"Ada"`) {
						t.Fatalf("missing success response: %s", w.Body.String())
					}
				})
			}
		})
	}
}

func TestPOSTValidatesAfterBindingPath(t *testing.T) {
	type input struct {
		ID   int    `json:"-" uri:"id" binding:"required,min=1"`
		Name string `json:"name" binding:"required"`
	}
	engine, registrar := newRouter()
	called := false
	if err := handler.POST(registrar, "/action/:id", "action", func(_ *gin.Context, req *input, res *response) error {
		called = true
		if req.ID != 42 || req.Name != "Ada" {
			t.Errorf("unexpected input: %+v", req)
		}
		res.ResultName = req.Name
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"42", "0", "-1"} {
		t.Run(id, func(t *testing.T) {
			called = false
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/action/"+id, strings.NewReader(`{"name":"Ada"}`))
			req.Header.Set("Content-Type", "application/json")
			engine.ServeHTTP(w, req)
			if id == "42" {
				if !called || w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"result_name":"Ada"`) {
					t.Fatalf("valid input returned %d %s, called=%v", w.Code, w.Body.String(), called)
				}
			} else if called || w.Code != http.StatusBadRequest || w.Body.Len() != 0 {
				t.Fatalf("invalid path returned %d %s, called=%v", w.Code, w.Body.String(), called)
			}
		})
	}
}

func TestPOSTRequiresJSONObjectForAnyRequest(t *testing.T) {
	engine, registrar := newRouter()
	called := false
	if err := handler.POST(registrar, "/action", "action", func(_ *gin.Context, req *any, res *response) error {
		called = true
		object, ok := (*req).(map[string]any)
		if !ok || object["name"] != "Ada" {
			t.Errorf("unexpected object: %v", *req)
		}
		res.ResultName = "Ada"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"array", `[]`, http.StatusBadRequest},
		{"string", `"Ada"`, http.StatusBadRequest},
		{"number", `1`, http.StatusBadRequest},
		{"boolean", `true`, http.StatusBadRequest},
		{"null", `null`, http.StatusBadRequest},
		{"object", " \n\t" + `{"name":"Ada"}` + "\r\n ", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			engine.ServeHTTP(w, req)
			if w.Code != tc.status || called != (tc.status == http.StatusOK) {
				t.Fatalf("status=%d, called=%v, want status=%d", w.Code, called, tc.status)
			}
			if tc.status == http.StatusBadRequest && w.Body.Len() != 0 {
				t.Fatalf("invalid input returned a body: %s", w.Body.String())
			}
			if tc.status == http.StatusOK && !strings.Contains(w.Body.String(), `"result_name":"Ada"`) {
				t.Fatalf("missing success response: %s", w.Body.String())
			}
		})
	}
}
