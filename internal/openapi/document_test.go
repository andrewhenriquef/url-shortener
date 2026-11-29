package openapi

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestDocumentRecordsRegisteredRoutes(t *testing.T) {
	public := chi.NewRouter()
	public.Post("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("posted"))
	})
	public.Get("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"service":"url-shortener"}`))
	})
	public.Get("/nested", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json; charset=utf-8")
		_, _ = w.Write([]byte(`{"user":{"name":"ada"},"ok":true,"n":1.5,"tags":["a"],"empty":[],"missing":null}`))
	})
	ops := chi.NewRouter()
	ops.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	doc, err := Document(
		Service{URL: "http://localhost:8080", Description: "public", Handler: public},
		Service{URL: "http://localhost:9090", Description: "ops", Handler: ops},
	)
	if err != nil {
		t.Fatal(err)
	}

	root := doc.Paths.Value("/").GetOperation(http.MethodGet)
	if root.OperationID != "getRoot" || (*root.Servers)[0].URL != "http://localhost:8080" {
		t.Fatalf("root operation = %#v", root)
	}
	if root.Responses.Value("200").Value.Content["application/json"] == nil {
		t.Fatal("root response is not application/json")
	}

	health := doc.Paths.Value("/healthz").GetOperation(http.MethodGet)
	if health.OperationID != "getHealthz" || (*health.Servers)[0].Description != "ops" {
		t.Fatalf("health operation = %#v", health)
	}
	if got := health.Responses.Value("200").Value.Content["*/*"].Schema.Value.Const; got != "ok" {
		t.Fatalf("health body = %#v", got)
	}

	nested := doc.Paths.Value("/nested").GetOperation(http.MethodGet)
	if nested.Responses.Value("200").Value.Content["application/vnd.api+json"] == nil {
		t.Fatal("charset was kept in the media type")
	}
}

func TestDocumentRejectsAHandlerThatDoesNotListRoutes(t *testing.T) {
	_, err := Document(Service{URL: "http://localhost:8080", Handler: http.NewServeMux()})
	if err == nil || !strings.Contains(err.Error(), "does not list routes") {
		t.Fatal(err)
	}
}

func TestDocumentRejectsTheSameRouteOnTwoServices(t *testing.T) {
	one := chi.NewRouter()
	one.Get("/x", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("one")) })
	two := chi.NewRouter()
	two.Get("/x", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("two")) })

	_, err := Document(
		Service{URL: "http://localhost:8080", Handler: one},
		Service{URL: "http://localhost:9090", Handler: two},
	)
	if err == nil || !strings.Contains(err.Error(), "GET /x is registered on") {
		t.Fatal(err)
	}
}

func TestDocumentRejectsInvalidJSON(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/bad", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{`))
	})
	_, err := Document(Service{URL: "http://localhost:8080", Handler: r})
	if err == nil || !strings.Contains(err.Error(), "response is not JSON") {
		t.Fatal(err)
	}
}

func TestRoutesOfReturnsTheWalkError(t *testing.T) {
	orig := walk
	t.Cleanup(func() { walk = orig })
	walk = func(chi.Routes, chi.WalkFunc) error { return errWalk }

	_, err := routesOf(Service{URL: "http://localhost:8080", Handler: chi.NewRouter()})
	if err != errWalk {
		t.Fatal(err)
	}
}

var errWalk = errors.New("walk failed")

func TestJSONSchemaRejectsUnsupportedValues(t *testing.T) {
	if _, err := jsonSchema(struct{}{}); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := jsonSchema(map[string]any{"a": struct{}{}}); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := jsonSchema([]any{struct{}{}}); err == nil {
		t.Fatal("expected an error")
	}
}
