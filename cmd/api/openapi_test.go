package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"gopkg.in/yaml.v3"

	"github.com/andrewoliveira/url-shortener/internal/openapi"
)

func TestOpenAPIDocumentMatchesTheHandlers(t *testing.T) {
	services := []openapi.Service{
		{URL: "http://localhost:8080", Description: "public", Handler: apiRouter()},
		{URL: "http://localhost:9090", Description: "ops", Handler: opsRouter()},
	}
	doc, err := openapi.Document(services...)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	checkOperations(t, doc, services)

	raw, err := doc.MarshalYAML()
	if err != nil {
		t.Fatal(err)
	}
	got, err := yaml.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	// The test runs with cmd/api as its working directory.
	const path = "../../api/openapi.yaml"
	if os.Getenv("UPDATE_OPENAPI") == "1" {
		// Owner-only mode. gosec G306 rejects 0644, and git still records a normal file.
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("api/openapi.yaml is stale\n%s", got)
	}
}

func checkOperations(t *testing.T, doc *openapi3.T, services []openapi.Service) {
	t.Helper()
	handlerAt := map[string]http.Handler{}
	for _, service := range services {
		handlerAt[service.URL] = service.Handler
	}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			serviceURL := (*op.Servers)[0].URL
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(method, serviceURL+path, nil)
			handlerAt[serviceURL].ServeHTTP(rec, req)
			if err := responseMatches(doc, path, item, method, op, req, rec); err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
		}
	}
}

// kin-openapi checks a response only when the route is filled in here.
func responseMatches(doc *openapi3.T, path string, item *openapi3.PathItem, method string, op *openapi3.Operation, req *http.Request, rec *httptest.ResponseRecorder) error {
	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request: req,
			Route: &routers.Route{
				Spec:      doc,
				Path:      path,
				PathItem:  item,
				Method:    method,
				Operation: op,
			},
		},
		Status: rec.Code,
		Header: rec.Header(),
	}
	input.SetBodyBytes(rec.Body.Bytes())
	return openapi3filter.ValidateResponse(context.Background(), input)
}
